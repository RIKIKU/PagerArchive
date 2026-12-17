// Package notify sends notifications to the phones and browsers people turn
// on (R93-R93g, ADR 0069): an alias's new jobs and large events, on purpose
// later than the page. Each is encrypted for one browser and handed to that
// browser's push service (RFC 8030, 8291, 8292). It never holds an address, a
// page's text or a capcode, and nothing it says, nor any push address or
// key, is ever logged.
package notify

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"
)

var b64 = base64.RawURLEncoding

// Subscription is where a browser's notifications go, as its
// PushSubscription.toJSON() gives it: the address at its push service and
// the keys to encrypt for it.
type Subscription struct {
	Endpoint string `json:"endpoint"`
	Keys     struct {
		P256dh string `json:"p256dh"`
		Auth   string `json:"auth"`
	} `json:"keys"`
}

const maxEndpoint = 2048

var errSubscription = errors.New("not a push subscription")

// check reports whether the subscription could be one: an https address on
// the usual port (any port in tests), with the browser's keys. Where it
// leads is the guard's to judge.
func (s Subscription) check(anyPort bool) (*url.URL, error) {
	u, err := url.Parse(s.Endpoint)
	if err != nil || len(s.Endpoint) > maxEndpoint || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" ||
		(!anyPort && u.Port() != "" && u.Port() != "443") {
		return nil, errSubscription
	}
	if _, _, err := s.keys(); err != nil {
		return nil, err
	}
	return u, nil
}

// keys are the browser's public key and its 16-byte secret.
func (s Subscription) keys() (*ecdh.PublicKey, []byte, error) {
	dec := func(v string) ([]byte, error) { return b64.DecodeString(strings.TrimRight(v, "=")) }
	raw, err := dec(s.Keys.P256dh)
	if err != nil {
		return nil, nil, errSubscription
	}
	pub, err := ecdh.P256().NewPublicKey(raw)
	if err != nil {
		return nil, nil, errSubscription
	}
	auth, err := dec(s.Keys.Auth)
	if err != nil || len(auth) != 16 {
		return nil, nil, errSubscription
	}
	return pub, auth, nil
}

// The body of every notification is padded to the same length, so its
// length says nothing to the push service; only a very long alias name needs
// the next step. A push service takes at most 4,096 bytes in all.
const (
	padStep    = 1024
	maxPlain   = 3 * padStep
	recordSize = 4096
)

var errTooLong = errors.New("the notification is too long")

// encrypt is plain for one browser as RFC 8291 has it: one aes128gcm record
// (RFC 8188), whose key comes from a new key pair, the browser's public key
// and its secret. Only the browser can read it.
func encrypt(s Subscription, plain []byte) ([]byte, error) {
	pub, auth, err := s.keys()
	if err != nil {
		return nil, err
	}
	if len(plain) > maxPlain {
		return nil, errTooLong
	}
	own, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	secret, err := own.ECDH(pub)
	if err != nil {
		return nil, err
	}
	ownPub := own.PublicKey().Bytes()
	ikm, err := hkdf.Key(sha256.New, secret, auth, "WebPush: info\x00"+string(pub.Bytes())+string(ownPub), 32)
	if err != nil {
		return nil, err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	key, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	// The plain text, the last record's delimiter, then zeros.
	size := padStep
	for size < len(plain) {
		size += padStep
	}
	padded := make([]byte, size+1)
	copy(padded, plain)
	padded[len(plain)] = 2

	out := make([]byte, 0, 16+4+1+len(ownPub)+len(padded)+aead.Overhead())
	out = append(out, salt...)
	out = binary.BigEndian.AppendUint32(out, recordSize)
	out = append(out, byte(len(ownPub)))
	out = append(out, ownPub...)
	return aead.Seal(out, nonce, padded, nil), nil
}

// pushKey is one of the server's key pairs (RFC 8292): the browser gives its
// push service the public half when it's turned on, and the service then
// takes notifications signed with the private half only.
type pushKey struct {
	id   int64
	priv *ecdsa.PrivateKey
	pub  []byte // uncompressed point, 65 bytes
}

func newKey() (private, public []byte, err error) {
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	return k.Bytes(), k.PublicKey().Bytes(), nil
}

func parseKey(id int64, private []byte) (*pushKey, error) {
	k, err := ecdh.P256().NewPrivateKey(private)
	if err != nil {
		return nil, err
	}
	p, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), private)
	if err != nil {
		return nil, err
	}
	return &pushKey{id: id, priv: p, pub: k.PublicKey().Bytes()}, nil
}

// authorization is the signed header for one push service: that this server
// sent it, until exp. contact is who to ask about it ("" leaves it out).
func (k *pushKey) authorization(endpoint *url.URL, contact string, exp time.Time) (string, error) {
	claims := map[string]any{"aud": endpoint.Scheme + "://" + endpoint.Host, "exp": exp.Unix()}
	if contact != "" {
		claims["sub"] = contact
	}
	body, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	signed := b64.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`)) + "." + b64.EncodeToString(body)
	sum := sha256.Sum256([]byte(signed))
	r, s, err := ecdsa.Sign(rand.Reader, k.priv, sum[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return "vapid t=" + signed + "." + b64.EncodeToString(sig) + ", k=" + b64.EncodeToString(k.pub), nil
}
