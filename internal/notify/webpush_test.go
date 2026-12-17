package notify

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/sha256"
	"strings"
	"testing"
	"time"

	"github.com/RIKIKU/PagerArchive/internal/profile"
	"github.com/RIKIKU/PagerArchive/internal/store/db"
)

// The worked example in RFC 8291, Appendix A: the key derivation the sender
// and browser share, read here as the browser does, and our own encryption
// read the same way.
const (
	rfcPlain   = "When I grow up, I want to be a watermelon"
	rfcPrivate = "q1dXpw3UpT5VOmu_cf_v6ih07Aems3njxI-JWgLcM94"
	rfcPublic  = "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4"
	rfcAuth    = "BTBZMqHH6r4Tts7J_aSIgg"
	rfcBody    = "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPTpK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN"
)

func dec(t *testing.T, s string) []byte {
	t.Helper()
	b, err := b64.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func open(t *testing.T, body []byte) string {
	t.Helper()
	priv, err := ecdh.P256().NewPrivateKey(dec(t, rfcPrivate))
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := ecdh.P256().NewPublicKey(body[21:86])
	if err != nil {
		t.Fatal(err)
	}
	secret, _ := priv.ECDH(theirs)
	ikm, _ := hkdf.Key(sha256.New, secret, dec(t, rfcAuth), "WebPush: info\x00"+string(dec(t, rfcPublic))+string(body[21:86]), 32)
	key, _ := hkdf.Key(sha256.New, ikm, body[:16], "Content-Encoding: aes128gcm\x00", 16)
	nonce, _ := hkdf.Key(sha256.New, ikm, body[:16], "Content-Encoding: nonce\x00", 12)
	block, _ := aes.NewCipher(key)
	aead, _ := cipher.NewGCM(block)
	plain, err := aead.Open(nil, nonce, body[86:], nil)
	if err != nil {
		t.Fatal(err)
	}
	return string(bytes.TrimSuffix(bytes.TrimRight(plain, "\x00"), []byte{2}))
}

func TestEncryptAsRFC8291(t *testing.T) {
	if got := open(t, dec(t, rfcBody)); got != rfcPlain {
		t.Fatalf("the RFC's own example reads %q", got)
	}
	var s Subscription
	s.Keys.P256dh, s.Keys.Auth = rfcPublic, rfcAuth
	short, err := encrypt(s, []byte(rfcPlain))
	if err != nil {
		t.Fatal(err)
	}
	if got := open(t, short); got != rfcPlain {
		t.Errorf("ours reads %q", got)
	}
	again, err := encrypt(s, []byte(rfcPlain))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(short[:86], again[:86]) {
		t.Error("two notifications share a salt or key")
	}
	longer, err := encrypt(s, []byte(strings.Repeat("x", 900)))
	if err != nil {
		t.Fatal(err)
	}
	if len(longer) != len(short) {
		t.Errorf("the length tells them apart: %d and %d bytes", len(short), len(longer))
	}
	most, err := encrypt(s, []byte(strings.Repeat("x", maxPlain)))
	if err != nil || len(most) > 4096 {
		t.Errorf("the longest: %d bytes, %v", len(most), err)
	}
	if _, err := encrypt(s, make([]byte, maxPlain+1)); err == nil {
		t.Error("one too long for a push service was encrypted")
	}
}

func TestSubscriptionsRefused(t *testing.T) {
	with := func(endpoint string) Subscription {
		s := Subscription{Endpoint: endpoint}
		s.Keys.P256dh, s.Keys.Auth = rfcPublic, rfcAuth
		return s
	}
	if _, err := with("https://push.example.test/abc").check(false); err != nil {
		t.Errorf("a good one is refused: %v", err)
	}
	if _, err := with("https://push.example.test:443/abc").check(false); err != nil {
		t.Errorf("port 443 is refused: %v", err)
	}
	for _, e := range []string{"", "http://push.example.test/abc", "https://push.example.test:8443/abc", "https://u:p@push.example.test/abc",
		"https:///abc", "ftp://push.example.test/", "https://push.example.test/" + strings.Repeat("a", maxEndpoint)} {
		if _, err := with(e).check(false); err == nil {
			t.Errorf("%.60q is allowed", e)
		}
	}
	bad := with("https://push.example.test/abc")
	bad.Keys.Auth = "AAAA"
	if _, err := bad.check(false); err == nil {
		t.Error("a short secret is allowed")
	}
	bad = with("https://push.example.test/abc")
	bad.Keys.P256dh = b64.EncodeToString(append([]byte{4}, make([]byte, 64)...))
	if _, err := bad.check(false); err == nil {
		t.Error("a public key that isn't a point is allowed")
	}
}

func TestText(t *testing.T) {
	str := func(s string) *string { return &s }
	melbourne, err := time.LoadLocation("Australia/Melbourne")
	if err != nil {
		t.Fatal(err)
	}
	s := &Service{Location: melbourne, Network: &profile.Network{Categories: []profile.Category{{Name: "Rescue", Codes: []string{"RES*"}}}},
		Agencies: map[string]*profile.Agency{"example-fire": {Labels: map[string]map[string]string{"event_type": {"HSF1": "House fire"}}}}}
	at := time.Date(2026, 12, 17, 3, 2, 0, 0, time.UTC)
	page := func(code, locality string, job *string) db.NotificationPageRow {
		m := db.NotificationPageRow{ID: 7, SentAt: at, AliasName: str("Station 1"), AgencyProfile: str("example-fire"), Locality: locality, JobNumber: job}
		if code != "" {
			m.EventType = &code
		}
		return m
	}
	for _, c := range []struct {
		m         db.NotificationPageRow
		body, url string
	}{
		{page("HSF1", "MADEUPTON", str("EX0000001")), "House fire, MADEUPTON. Paged 14:02.", "/jobs/EX0000001"},
		{page("RES2", "", str("A/B 1")), "Rescue. Paged 14:02.", "/jobs/A%2FB%201"},
		{page("ZZZ9", "MADEUPTON", nil), "MADEUPTON. Paged 14:02.", "/messages/7"}, // an unknown code isn't shown
		{page("", " ", nil), "Paged 14:02.", "/messages/7"},
	} {
		if got := s.jobText(c.m); got != (content{Title: "Station 1", Body: c.body, URL: c.url, Tag: "job-7"}) {
			t.Errorf("got %+v, want %q %q", got, c.body, c.url)
		}
	}
	for _, c := range []struct {
		areas       []string
		jobs        int64
		title, body string
	}{
		{nil, 0, "Large event", "Started 14:02."},
		{[]string{"District 1"}, 1, "Large event: District 1", "1 job so far. Started 14:02."},
		{[]string{"District 1", "District 2"}, 4, "Large event: District 1 and District 2", "4 jobs so far. Started 14:02."},
		{[]string{"District 1", "District 2", "District 3"}, 4, "Large event: District 1 and 2 more", "4 jobs so far. Started 14:02."},
	} {
		if got := s.eventText(db.NotificationEventRow{ID: 9, FirstAt: at, Jobs: c.jobs}, c.areas, 7); got != (content{Title: c.title, Body: c.body, URL: "/large-events/9", Tag: "large_event-7"}) {
			t.Errorf("got %+v, want %q %q", got, c.title, c.body)
		}
	}
}
