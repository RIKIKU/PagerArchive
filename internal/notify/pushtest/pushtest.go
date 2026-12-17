// Package pushtest is a push service and the browsers it serves, for tests:
// it checks each request as a real one would, and decrypts it with the
// browser's own keys, written from RFC 8188, 8291 and 8292 apart from the
// code it checks.
package pushtest

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"
)

var b64 = base64.RawURLEncoding

// Message is one notification as a browser gets it.
type Message struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	URL   string `json:"url"`
	Tag   string `json:"tag"`
	// Receipt is a reminder's, which its service worker hands back (R93i).
	Receipt string `json:"receipt"`
	// What the push service sees.
	Raw    string      `json:"-"` // the decrypted text
	Header http.Header `json:"-"`
	Size   int         `json:"-"`
	Claims map[string]any
}

// Server is the push service.
type Server struct {
	*httptest.Server
	mu       sync.Mutex
	browsers map[string]*Browser
	requests int
	problems []string
	// Answer, if set, answers instead of taking the notification.
	answer func(w http.ResponseWriter) bool
}

// Browser is one that has turned on notifications.
type Browser struct {
	s       *Server
	path    string
	key     *ecdh.PrivateKey
	auth    []byte
	server  string // the applicationServerKey it was turned on with
	gotten  []Message
	expired bool
}

// New starts a push service.
func New() *Server {
	s := &Server{browsers: map[string]*Browser{}}
	s.Server = httptest.NewTLSServer(http.HandlerFunc(s.serve))
	return s
}

// TLS trusts the push service's certificate.
func (s *Server) TLS() *tls.Config {
	pool := x509.NewCertPool()
	pool.AddCert(s.Certificate())
	return &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
}

// Answer has every request answered by f, until f is nil or returns false.
func (s *Server) Answer(f func(w http.ResponseWriter) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answer = f
}

// Requests is how many requests there have been, and Problems what was wrong
// with any.
func (s *Server) Requests() int { s.mu.Lock(); defer s.mu.Unlock(); return s.requests }

// Problems is what was wrong with any request.
func (s *Server) Problems() []string { s.mu.Lock(); defer s.mu.Unlock(); return s.problems }

// Subscribe is a browser subscribing with the server's public key.
func (s *Server) Subscribe(publicKey string) *Browser {
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		panic(err)
	}
	b := &Browser{s: s, key: k, auth: make([]byte, 16), server: publicKey}
	id := make([]byte, 16)
	_, _ = rand.Read(b.auth)
	_, _ = rand.Read(id)
	b.path = "/push/" + b64.EncodeToString(id)
	s.mu.Lock()
	s.browsers[b.path] = b
	s.mu.Unlock()
	return b
}

// Endpoint is the browser's push address.
func (b *Browser) Endpoint() string { return b.s.URL + b.path }

// JSON is PushSubscription.toJSON().
func (b *Browser) JSON() map[string]any {
	return map[string]any{"endpoint": b.Endpoint(), "keys": map[string]any{
		"p256dh": b64.EncodeToString(b.key.PublicKey().Bytes()), "auth": b64.EncodeToString(b.auth)}}
}

// Keys are its keys as sent, which no log may hold.
func (b *Browser) Keys() []string {
	return []string{b64.EncodeToString(b.key.PublicKey().Bytes()), b64.EncodeToString(b.auth)}
}

// Expire has the push service forget the browser (410).
func (b *Browser) Expire() { b.s.mu.Lock(); defer b.s.mu.Unlock(); b.expired = true }

// Got is every notification it's had.
func (b *Browser) Got() []Message {
	b.s.mu.Lock()
	defer b.s.mu.Unlock()
	return append([]Message(nil), b.gotten...)
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	s.requests++
	b, answer := s.browsers[r.URL.Path], s.answer
	s.mu.Unlock()
	if answer != nil && answer(w) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if b == nil || b.expired {
		w.WriteHeader(http.StatusGone)
		return
	}
	m, err := b.read(r, body)
	if err != nil {
		s.problems = append(s.problems, err.Error())
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	b.gotten = append(b.gotten, m)
	w.WriteHeader(http.StatusCreated)
}

func (b *Browser) read(r *http.Request, body []byte) (Message, error) {
	m := Message{Header: r.Header.Clone(), Size: len(body)}
	if r.Method != http.MethodPost || r.Header.Get("Content-Encoding") != "aes128gcm" || r.Header.Get("TTL") == "" || len(body) > 4096 {
		return m, fmt.Errorf("not a push request: %s, %d bytes, %v", r.Method, len(body), r.Header)
	}
	if t := r.Header.Get("Topic"); len(t) > 32 {
		return m, fmt.Errorf("topic of %d characters", len(t))
	}
	var err error
	if m.Claims, err = b.verify(r); err != nil {
		return m, err
	}
	plain, err := b.decrypt(body)
	if err != nil {
		return m, err
	}
	m.Raw = string(plain)
	return m, json.Unmarshal(plain, &m)
}

// verify checks the Authorization header (RFC 8292).
func (b *Browser) verify(r *http.Request) (map[string]any, error) {
	rest, ok := strings.CutPrefix(r.Header.Get("Authorization"), "vapid t=")
	token, key, ok2 := strings.Cut(rest, ", k=")
	if !ok || !ok2 || key != b.server {
		return nil, fmt.Errorf("authorization isn't signed with the key the browser was given")
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("not a JWT")
	}
	raw, _ := b64.DecodeString(key)
	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), raw)
	if err != nil {
		return nil, err
	}
	sig, _ := b64.DecodeString(parts[2])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if len(sig) != 64 || !ecdsa.Verify(pub, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		return nil, fmt.Errorf("bad signature")
	}
	claims := map[string]any{}
	p, _ := b64.DecodeString(parts[1])
	if err := json.Unmarshal(p, &claims); err != nil {
		return nil, err
	}
	exp, _ := claims["exp"].(float64)
	if left := time.Until(time.Unix(int64(exp), 0)); claims["aud"] != b.s.URL || left <= 0 || left > 24*time.Hour {
		return nil, fmt.Errorf("claims %v", claims)
	}
	return claims, nil
}

func mac(key []byte, parts ...[]byte) []byte {
	h := hmac.New(sha256.New, key)
	for _, p := range parts {
		h.Write(p)
	}
	return h.Sum(nil)
}

// decrypt reads one aes128gcm record (RFC 8188) as the browser (RFC 8291).
func (b *Browser) decrypt(body []byte) ([]byte, error) {
	if len(body) < 21 || len(body) < 21+int(body[20]) {
		return nil, fmt.Errorf("short body")
	}
	salt, size, theirs := body[:16], binary.BigEndian.Uint32(body[16:20]), body[21:21+int(body[20])]
	record := body[21+int(body[20]):]
	if uint32(len(record)) > size {
		return nil, fmt.Errorf("a record of %d bytes, over its size %d", len(record), size)
	}
	pub, err := ecdh.P256().NewPublicKey(theirs)
	if err != nil {
		return nil, err
	}
	shared, err := b.key.ECDH(pub)
	if err != nil {
		return nil, err
	}
	prk := mac(b.auth, shared)
	ikm := mac(prk, []byte("WebPush: info\x00"), b.key.PublicKey().Bytes(), theirs, []byte{1})
	prk = mac(salt, ikm)
	cek := mac(prk, []byte("Content-Encoding: aes128gcm\x00\x01"))[:16]
	nonce := mac(prk, []byte("Content-Encoding: nonce\x00\x01"))[:12]
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	plain, err := aead.Open(nil, nonce, record, nil)
	if err != nil {
		return nil, err
	}
	plain = bytes.TrimRight(plain, "\x00")
	if len(plain) == 0 || plain[len(plain)-1] != 2 {
		return nil, fmt.Errorf("no last-record delimiter")
	}
	return plain[:len(plain)-1], nil
}
