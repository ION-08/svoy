package proto

import (
	"bytes"
	"crypto/rand"
	"testing"
	"time"
)

func key() []byte { k := make([]byte, 32); rand.Read(k); return k }

func TestHelloRoundTrip(t *testing.T) {
	k := key()
	var b bytes.Buffer
	h := &Hello{UserID: 7, MaxDown: 12345}
	rand.Read(h.SessionID[:])
	if err := WriteHello(&b, k, h); err != nil {
		t.Fatal(err)
	}
	raw := b.Bytes()
	if raw[0] != 0 {
		t.Fatal("hello must start with a zero byte (decoy split relies on it)")
	}
	if len(raw) != HelloLen+int(h.PadLen) {
		t.Fatalf("len %d", len(raw))
	}
	got, err := ParseHelloHeader(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got.UserID != 7 || got.MaxDown != 12345 || got.SessionID != h.SessionID {
		t.Fatal("fields differ")
	}
	if err := VerifyHello(raw, k, got); err != nil {
		t.Fatal(err)
	}
	if VerifyHello(raw, key(), got) == nil {
		t.Fatal("wrong key accepted")
	}
	raw[20] ^= 1
	if VerifyHello(raw, k, got) == nil {
		t.Fatal("tampered hello accepted")
	}
}

func TestHelloClockSkew(t *testing.T) {
	k := key()
	h := &Hello{UserID: 1, TimeMs: time.Now().Add(-10 * time.Minute).UnixMilli()}
	fixed := h.marshalFixed()
	raw := append(fixed, mac(k, []byte("svp1-hello"), fixed)...)
	p, _ := ParseHelloHeader(raw)
	if VerifyHello(raw, k, p) == nil {
		t.Fatal("old hello accepted")
	}
}

func TestWelcome(t *testing.T) {
	k := key()
	var n [16]byte
	rand.Read(n[:])
	var b bytes.Buffer
	w := &Welcome{IPv4: [4]byte{10, 77, 0, 9}, MTU: 1380}
	WriteWelcome(&b, k, n, w)
	got, err := ReadWelcome(bytes.NewReader(b.Bytes()), k, n)
	if err != nil || got.IPv4 != w.IPv4 || got.MTU != 1380 {
		t.Fatal(err, got)
	}
	if _, err := ReadWelcome(bytes.NewReader(b.Bytes()), key(), n); err == nil {
		t.Fatal("forged welcome accepted")
	}
}

func TestFrames(t *testing.T) {
	var b bytes.Buffer
	pp := PadPolicy{Bucket: 64, MaxRandom: 40}
	msgs := [][]byte{{}, []byte("x"), bytes.Repeat([]byte("y"), 1500), bytes.Repeat([]byte("z"), 65000)}
	for _, m := range msgs {
		b.Write(EncodeFrame(TData, m, pp))
	}
	buf := make([]byte, FrameBufSize)
	for _, m := range msgs {
		ty, p, _, err := ReadFrame(&b, buf)
		if err != nil || ty != TData || !bytes.Equal(p, m) {
			t.Fatalf("frame mismatch len %d: %v", len(m), err)
		}
	}
}
