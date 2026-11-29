//go:build windows

package client

import (
	"encoding/binary"
	"fmt"
	"net"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"svoy/internal/wintun"
)

// Windows design:
//   * Wintun adapter "Svoy" with two half-default routes 0.0.0.0/1 and
//     128.0.0.0/1 (+ ::/1, 8000::/1). They stay while the app runs, so with no
//     live session traffic falls into the adapter and is dropped (kill switch).
//   * Our own carrier sockets are pinned to the physical default interface
//     with IP_UNICAST_IF, so they go around the tunnel.
//   * Firewall rules block DNS (53/853) to anything but the tunnel resolver
//     and all global IPv6 (the servers carry IPv4 only) to stop leaks.

type platState struct {
	dev     *wintun.Device
	physIdx atomic.Uint32
	addr4   string
	addr6   string
	mu      sync.Mutex
}

const (
	ipUnicastIf   = 31
	ipv6UnicastIf = 31
	fwPrefix      = "Svoy-"
)

var (
	iphlp               = syscall.NewLazyDLL("iphlpapi.dll")
	procGetIpForwardTbl = iphlp.NewProc("GetIpForwardTable")
)

// Hidden runs a console tool without flashing a window.
func Hidden(args ...string) *exec.Cmd {
	cmd := exec.Command(args[0], args[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	return cmd
}

func run(args ...string) error {
	out, err := Hidden(args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func runQuiet(args ...string) { _ = Hidden(args...).Run() }

type fwdRow struct {
	Dest, Mask, Policy, NextHop, IfIndex, Type, Proto, Age, NextHopAS uint32
	Metric1, Metric2, Metric3, Metric4, Metric5                       uint32
}

func ipv4Routes() []fwdRow {
	var size uint32
	procGetIpForwardTbl.Call(0, uintptr(unsafe.Pointer(&size)), 0)
	if size == 0 {
		return nil
	}
	buf := make([]byte, size+1024)
	size = uint32(len(buf))
	if r, _, _ := procGetIpForwardTbl.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0); r != 0 {
		return nil
	}
	n := binary.LittleEndian.Uint32(buf)
	rows := make([]fwdRow, 0, n)
	for i := uint32(0); i < n; i++ {
		off := 4 + int(i)*56
		if off+56 > len(buf) {
			break
		}
		var r fwdRow
		f := (*[14]uint32)(unsafe.Pointer(&r))
		for j := 0; j < 14; j++ {
			f[j] = binary.LittleEndian.Uint32(buf[off+j*4:])
		}
		rows = append(rows, r)
	}
	return rows
}

// PhysicalIfIndex returns the interface of the best real default route.
func PhysicalIfIndex(exclude uint32) uint32 {
	best, bestM := uint32(0), uint32(1<<31)
	for _, r := range ipv4Routes() {
		if r.Dest == 0 && r.Mask == 0 && r.IfIndex != exclude && r.Metric1 < bestM {
			best, bestM = r.IfIndex, r.Metric1
		}
	}
	return best
}

// BoundControl pins a socket to interface idx (0 = no pinning).
func BoundControl(idx func() uint32) func(network, address string, rc syscall.RawConn) error {
	return func(network, address string, rc syscall.RawConn) error {
		i := idx()
		if i == 0 {
			return nil
		}
		var serr error
		rc.Control(func(fd uintptr) {
			h := syscall.Handle(fd)
			if strings.HasSuffix(network, "6") {
				serr = syscall.SetsockoptInt(h, syscall.IPPROTO_IPV6, ipv6UnicastIf, int(i))
			} else {
				var be [4]byte
				binary.BigEndian.PutUint32(be[:], i)
				serr = syscall.SetsockoptInt(h, syscall.IPPROTO_IP, ipUnicastIf, int(binary.LittleEndian.Uint32(be[:])))
			}
		})
		return serr
	}
}

func (c *Client) tunIndex() uint32 {
	if c.plat.dev == nil {
		return 0
	}
	return c.plat.dev.Index
}

func (c *Client) physIndex() uint32 {
	if i := c.plat.physIdx.Load(); i != 0 {
		return i
	}
	i := PhysicalIfIndex(c.tunIndex())
	c.plat.physIdx.Store(i)
	return i
}

func (c *Client) dialControl() func(network, address string, rc syscall.RawConn) error {
	return BoundControl(c.physIndex)
}

func (c *Client) platOpen() error {
	name := c.cfg.TunName
	if name == "" || name == "svoy0" {
		name = "Svoy"
	}
	CleanupFirewall()
	d, err := wintun.Open(name, "Svoy")
	if err != nil {
		return err
	}
	c.plat.dev = d
	c.tun = d
	idx := fmt.Sprint(d.Index)
	runQuiet("netsh", "interface", "ipv4", "set", "interface", idx, "metric=1", "dadtransmits=0", "store=active")
	runQuiet("netsh", "interface", "ipv6", "set", "interface", idx, "metric=1", "dadtransmits=0", "store=active")
	runQuiet("netsh", "interface", "ipv4", "set", "subinterface", idx, fmt.Sprintf("mtu=%d", c.mtu()), "store=active")
	return nil
}

func (c *Client) mtu() int { return 1380 }

func (c *Client) platClose() {
	if c.plat.dev != nil {
		c.plat.dev.Close()
	}
}

func (c *Client) halfRoutes() error {
	idx := fmt.Sprint(c.plat.dev.Index)
	var first error
	for _, p := range []string{"0.0.0.0/1", "128.0.0.0/1"} {
		if err := run("netsh", "interface", "ipv4", "add", "route", p, idx, "0.0.0.0", "metric=1", "store=active"); err != nil && !strings.Contains(err.Error(), "exist") && first == nil {
			first = err
		}
	}
	for _, p := range []string{"::/1", "8000::/1"} {
		runQuiet("netsh", "interface", "ipv6", "add", "route", p, idx, "::", "metric=1", "store=active")
	}
	return first
}

func (c *Client) routesPresent() bool {
	idx := c.plat.dev.Index
	n := 0
	for _, r := range ipv4Routes() {
		if r.IfIndex == idx && r.Mask == 0x00000080 && (r.Dest == 0 || r.Dest == 0x00000080) { // little-endian 128.0.0.0
			n++
		}
	}
	return n >= 2
}

func (c *Client) platKillOn() error {
	// Placeholder address so routes can be attached before the first session.
	runQuiet("netsh", "interface", "ipv4", "set", "address", fmt.Sprint(c.plat.dev.Index), "static", "10.77.0.254", "255.255.255.0")
	time.Sleep(300 * time.Millisecond)
	if err := c.halfRoutes(); err != nil {
		return err
	}
	if err := firewallOn(); err != nil {
		return err
	}
	c.routesUp = true
	go c.watchdog()
	return nil
}

// watchdog re-adds half-default routes and follows Wi-Fi/LAN switches.
func (c *Client) watchdog() {
	for !c.stopped() {
		c.sleep(3 * time.Second)
		if c.stopped() {
			return
		}
		if p := PhysicalIfIndex(c.tunIndex()); p != 0 && p != c.plat.physIdx.Load() {
			c.plat.physIdx.Store(p)
			c.logf("network changed (interface %d): reconnecting", p)
			if s := c.cur.Load(); s != nil {
				s.fatal(fmt.Errorf("network changed"))
			}
		}
		if !c.routesPresent() {
			c.halfRoutes()
		}
	}
}

func (c *Client) platKillOff() {
	CleanupFirewall()
	c.routesUp = false
}

func (c *Client) platAddr(p4, p6 string, mtu int) error {
	c.plat.mu.Lock()
	defer c.plat.mu.Unlock()
	idx := fmt.Sprint(c.plat.dev.Index)
	ip4, n4, err := net.ParseCIDR(p4)
	if err != nil {
		return err
	}
	if c.plat.addr4 != ip4.String() {
		mask := net.IP(n4.Mask).String()
		if err := run("netsh", "interface", "ipv4", "set", "address", idx, "static", ip4.String(), mask); err != nil {
			return err
		}
		c.plat.addr4 = ip4.String()
		if c.routesUp {
			time.Sleep(300 * time.Millisecond)
			c.halfRoutes()
		}
	}
	if ip6, _, err := net.ParseCIDR(p6); err == nil && c.plat.addr6 != ip6.String() {
		runQuiet("netsh", "interface", "ipv6", "add", "address", idx, ip6.String()+"/64", "store=active")
		c.plat.addr6 = ip6.String()
	}
	return nil
}

func (c *Client) platDNS(gw4, gw6 string) {
	idx := fmt.Sprint(c.plat.dev.Index)
	runQuiet("netsh", "interface", "ipv4", "set", "dnsservers", idx, "static", gw4, "register=none", "validate=no")
	runQuiet("ipconfig", "/flushdns")
}

func (c *Client) platDNSRestore() {}

// firewallOn blocks DNS around the tunnel and global IPv6.
func firewallOn() error {
	CleanupFirewall()
	notTunnelDNS := "0.0.0.0-10.76.255.255,10.78.0.0-255.255.255.255,10.77.0.0,10.77.0.2-10.77.0.255"
	rules := [][]string{
		{"name=" + fwPrefix + "DNS-UDP", "dir=out", "action=block", "protocol=UDP", "remoteport=53,853", "remoteip=" + notTunnelDNS},
		{"name=" + fwPrefix + "DNS-TCP", "dir=out", "action=block", "protocol=TCP", "remoteport=53,853", "remoteip=" + notTunnelDNS},
		{"name=" + fwPrefix + "IPv6", "dir=out", "action=block", "remoteip=2000::/3"},
	}
	for _, r := range rules {
		if err := run(append([]string{"netsh", "advfirewall", "firewall", "add", "rule"}, r...)...); err != nil {
			return err
		}
	}
	return nil
}

// CleanupFirewall removes our rules (also after a crash).
func CleanupFirewall() {
	for _, n := range []string{"DNS-UDP", "DNS-TCP", "IPv6"} {
		runQuiet("netsh", "advfirewall", "firewall", "delete", "rule", "name="+fwPrefix+n)
	}
}
