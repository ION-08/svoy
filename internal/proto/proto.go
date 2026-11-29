// Package proto implements SVP-1, the "Свой" wire protocol.
//
// Outer layer: TCP + TLS 1.3 with a real certificate, indistinguishable at the
// TLS layer from an ordinary HTTPS website. Everything below lives inside the
// encrypted TLS stream, so an observer never sees it.
//
// Inner layer:
//
//	client -> server  HELLO  (56 bytes + MAC + random padding)
//	server -> client  WELCOME (MAC + addresses + random padding)
//	both directions   FRAMES: type(1) | payloadLen(2) | padLen(2) | payload | pad
//
// A connection whose first bytes are not a valid HELLO (for example a browser
// or an active prober) is handed to an ordinary web server that serves the
// cover site, so the server looks like a website to anyone without a key.
package proto

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/big"
	"time"
)

const (
	HelloFixed   = 56 // bytes covered by the MAC
	MACLen       = 32
	HelloLen     = HelloFixed + MACLen
	MaxHelloPad  = 600
	WelcomeFixed = MACLen + 4 + 16 + 2 + 2 // mac | ipv4 | ipv6 | mtu | padLen
	MaxSkew      = 120 * time.Second

	FrameHdr     = 5
	MaxPayload   = 65535
	DefaultMTU   = 1380
)

// Frame types.
const (
	TData       byte = 1 // IP packet
	TPing       byte = 2 // 8-byte id
	TPong       byte = 3 // 8-byte id
	TProbe      byte = 4 // 4-byte requested reply size | filler
	TProbeReply byte = 5 // filler
	TClose      byte = 6
)

// Hello flags.
const (
	FlagNewSession uint32 = 1 << 0
)

type Hello struct {
	UserID    uint32
	TimeMs    int64
	Nonce     [16]byte
	SessionID [16]byte
	Flags     uint32
	// MaxDown asks the server to stop using this carrier for downstream data
	// after this many payload bytes (0 = unlimited). Used against
	// "freeze after N KB" middleboxes.
	MaxDown uint32
	PadLen  uint16
}

func mac(key []byte, parts ...[]byte) []byte {
	m := hmac.New(sha256.New, key)
	for _, p := range parts {
		m.Write(p)
	}
	return m.Sum(nil)
}

// RandPad returns n random bytes.
func RandPad(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

// RandInt returns a uniform int in [lo, hi].
func RandInt(lo, hi int) int {
	if hi <= lo {
		return lo
	}
	n, _ := rand.Int(rand.Reader, big.NewInt(int64(hi-lo+1)))
	return lo + int(n.Int64())
}

func (h *Hello) marshalFixed() []byte {
	b := make([]byte, HelloFixed)
	binary.BigEndian.PutUint32(b[0:], h.UserID)
	binary.BigEndian.PutUint64(b[4:], uint64(h.TimeMs))
	copy(b[12:28], h.Nonce[:])
	copy(b[28:44], h.SessionID[:])
	binary.BigEndian.PutUint32(b[44:], h.Flags)
	binary.BigEndian.PutUint32(b[48:], h.MaxDown)
	binary.BigEndian.PutUint16(b[52:], h.PadLen)
	// b[54:56] reserved
	return b
}

// WriteHello sends a HELLO authenticated with the user's key.
func WriteHello(w io.Writer, key []byte, h *Hello) error {
	rand.Read(h.Nonce[:])
	h.TimeMs = time.Now().UnixMilli()
	h.PadLen = uint16(RandInt(40, MaxHelloPad))
	fixed := h.marshalFixed()
	out := append(fixed, mac(key, []byte("svp1-hello"), fixed)...)
	out = append(out, RandPad(int(h.PadLen))...)
	_, err := w.Write(out)
	return err
}

// ParseHelloHeader parses the fixed part without verifying it. The caller
// looks up the user's key by UserID and then calls VerifyHello.
func ParseHelloHeader(b []byte) (*Hello, error) {
	if len(b) < HelloLen {
		return nil, errors.New("short hello")
	}
	h := &Hello{}
	h.UserID = binary.BigEndian.Uint32(b[0:])
	h.TimeMs = int64(binary.BigEndian.Uint64(b[4:]))
	copy(h.Nonce[:], b[12:28])
	copy(h.SessionID[:], b[28:44])
	h.Flags = binary.BigEndian.Uint32(b[44:])
	h.MaxDown = binary.BigEndian.Uint32(b[48:])
	h.PadLen = binary.BigEndian.Uint16(b[52:])
	if h.PadLen > MaxHelloPad {
		return nil, errors.New("bad pad")
	}
	return h, nil
}

func VerifyHello(b []byte, key []byte, h *Hello) error {
	want := mac(key, []byte("svp1-hello"), b[:HelloFixed])
	if !hmac.Equal(want, b[HelloFixed:HelloLen]) {
		return errors.New("bad mac")
	}
	skew := time.Since(time.UnixMilli(h.TimeMs))
	if skew > MaxSkew || skew < -MaxSkew {
		return fmt.Errorf("clock skew %v", skew)
	}
	return nil
}

type Welcome struct {
	IPv4 [4]byte
	IPv6 [16]byte
	MTU  uint16
}

func WriteWelcome(w io.Writer, key []byte, nonce [16]byte, wl *Welcome) error {
	pad := RandInt(20, 400)
	body := make([]byte, 4+16+2+2)
	copy(body[0:4], wl.IPv4[:])
	copy(body[4:20], wl.IPv6[:])
	binary.BigEndian.PutUint16(body[20:], wl.MTU)
	binary.BigEndian.PutUint16(body[22:], uint16(pad))
	out := append(mac(key, []byte("svp1-welcome"), nonce[:], body), body...)
	out = append(out, RandPad(pad)...)
	_, err := w.Write(out)
	return err
}

func ReadWelcome(r io.Reader, key []byte, nonce [16]byte) (*Welcome, error) {
	b := make([]byte, WelcomeFixed)
	if _, err := io.ReadFull(r, b); err != nil {
		return nil, fmt.Errorf("read welcome: %w", err)
	}
	body := b[MACLen:]
	if !hmac.Equal(b[:MACLen], mac(key, []byte("svp1-welcome"), nonce[:], body)) {
		return nil, errors.New("server failed authentication (wrong server or key)")
	}
	wl := &Welcome{}
	copy(wl.IPv4[:], body[0:4])
	copy(wl.IPv6[:], body[4:20])
	wl.MTU = binary.BigEndian.Uint16(body[20:])
	pad := binary.BigEndian.Uint16(body[22:])
	if _, err := io.CopyN(io.Discard, r, int64(pad)); err != nil {
		return nil, err
	}
	return wl, nil
}

// PadPolicy decides how many padding bytes to add to a frame.
type PadPolicy struct {
	// Bucket rounds frame sizes up to multiples of this (0 = off).
	Bucket int
	// MaxRandom adds 0..MaxRandom random bytes.
	MaxRandom int
}

func (p PadPolicy) padFor(payload int) int {
	n := 0
	if p.Bucket > 0 {
		total := FrameHdr + payload
		if r := total % p.Bucket; r != 0 {
			n = p.Bucket - r
		}
	}
	if p.MaxRandom > 0 {
		n += RandInt(0, p.MaxRandom)
	}
	if payload+n > MaxPayload {
		n = MaxPayload - payload
	}
	if n > 65535 {
		n = 65535
	}
	return n
}

// EncodeFrame builds a frame into a new buffer.
func EncodeFrame(t byte, payload []byte, pp PadPolicy) []byte {
	pad := pp.padFor(len(payload))
	b := make([]byte, FrameHdr+len(payload)+pad)
	b[0] = t
	binary.BigEndian.PutUint16(b[1:], uint16(len(payload)))
	binary.BigEndian.PutUint16(b[3:], uint16(pad))
	copy(b[FrameHdr:], payload)
	if pad > 0 {
		rand.Read(b[FrameHdr+len(payload):])
	}
	return b
}

// ReadFrame reads one frame. buf must be at least FrameHdr+MaxPayload*2.
func ReadFrame(r io.Reader, buf []byte) (t byte, payload []byte, wire int, err error) {
	if _, err = io.ReadFull(r, buf[:FrameHdr]); err != nil {
		return
	}
	t = buf[0]
	pl := int(binary.BigEndian.Uint16(buf[1:]))
	pad := int(binary.BigEndian.Uint16(buf[3:]))
	if _, err = io.ReadFull(r, buf[FrameHdr:FrameHdr+pl+pad]); err != nil {
		return
	}
	return t, buf[FrameHdr : FrameHdr+pl], FrameHdr + pl + pad, nil
}

// FrameBufSize is the buffer size ReadFrame needs.
const FrameBufSize = FrameHdr + 2*65536
