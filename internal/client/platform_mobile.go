//go:build ios || android

package client

import (
	"errors"
	"net"
	"os"
	"strings"
	"sync"
	"syscall"
)

// MobileHost is implemented by the phone app (Swift / Kotlin).
type MobileHost interface {
	// Configure sets up the OS tunnel. Returns a TUN file descriptor
	// (Android) or -1 when packets flow through InputPacket/WritePacket (iOS).
	Configure(ip4, ip6 string, mtu int, dns string) (fd int, err error)
	WritePacket(p []byte)
	Protect(fd int) bool
}

type mobDev struct {
	host   MobileHost
	in     chan []byte
	mu     sync.Mutex
	f      *os.File
	closed chan struct{}
	once   sync.Once
}

func newMobDev(h MobileHost) *mobDev {
	return &mobDev{host: h, in: make(chan []byte, 512), closed: make(chan struct{})}
}

// Input is called by the app with one packet read from the OS (iOS).
func (d *mobDev) Input(p []byte) {
	select {
	case d.in <- p:
	default: // full: drop like a NIC
	}
}

func (d *mobDev) Read(b []byte) (int, error) {
	select {
	case p := <-d.in:
		return copy(b, p), nil
	case <-d.closed:
		return 0, errors.New("closed")
	}
}

func (d *mobDev) Write(p []byte) (int, error) {
	d.mu.Lock()
	f := d.f
	d.mu.Unlock()
	if f != nil {
		return f.Write(p)
	}
	d.host.WritePacket(append([]byte(nil), p...))
	return len(p), nil
}

func (d *mobDev) setFile(f *os.File) {
	d.mu.Lock()
	old := d.f
	d.f = f
	d.mu.Unlock()
	if old != nil {
		old.Close()
	}
	go func() {
		buf := make([]byte, 65536)
		for {
			n, err := f.Read(buf)
			if err != nil {
				return
			}
			d.Input(append([]byte(nil), buf[:n]...))
		}
	}()
}

func (d *mobDev) Close() error {
	d.once.Do(func() { close(d.closed) })
	d.mu.Lock()
	if d.f != nil {
		d.f.Close()
	}
	d.mu.Unlock()
	return nil
}

type platState struct {
	dev  *mobDev
	addr string
}

// AttachMobile must be called before Run on phones.
func (c *Client) AttachMobile(h MobileHost) { c.plat.dev = newMobDev(h) }

// InputPacket feeds one packet from the OS into the tunnel (iOS).
func (c *Client) InputPacket(p []byte) {
	if c.plat.dev != nil {
		c.plat.dev.Input(p)
	}
}

func (c *Client) dialControl() func(network, address string, rc syscall.RawConn) error {
	return func(network, address string, rc syscall.RawConn) error {
		if c.plat.dev == nil {
			return nil
		}
		var ok = true
		rc.Control(func(fd uintptr) { ok = c.plat.dev.host.Protect(int(fd)) })
		if !ok {
			return errors.New("protect failed")
		}
		return nil
	}
}

func (c *Client) platOpen() error {
	if c.plat.dev == nil {
		return errors.New("mobile host not attached")
	}
	c.tun = c.plat.dev
	return nil
}

func (c *Client) platClose() {
	if c.plat.dev != nil {
		c.plat.dev.Close()
	}
}

// On phones the OS keeps the tunnel interface (and its routes) while we
// reconnect, so traffic cannot bypass it: the kill switch is implicit.
func (c *Client) platKillOn() error { c.routesUp = true; return nil }
func (c *Client) platKillOff()      { c.routesUp = false }

func (c *Client) platAddr(p4, p6 string, mtu int) error {
	ip4, _, err := net.ParseCIDR(p4)
	if err != nil {
		return err
	}
	ip6 := ""
	if a, _, err := net.ParseCIDR(p6); err == nil {
		ip6 = a.String()
	}
	key := p4 + "|" + p6
	if c.plat.addr == key {
		return nil
	}
	gw := ip4.To4()
	dns := net.IPv4(gw[0], gw[1], gw[2], 1).String()
	fd, err := c.plat.dev.host.Configure(ip4.String(), ip6, mtu, dns)
	if err != nil {
		return err
	}
	if fd >= 0 {
		c.plat.dev.setFile(os.NewFile(uintptr(fd), "tun"))
	}
	c.plat.addr = key
	return nil
}

func (c *Client) platDNS(gw4, gw6 string) {}
func (c *Client) platDNSRestore()         {}

var _ = strings.TrimSpace
