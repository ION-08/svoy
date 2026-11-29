//go:build linux && !android

package client

import (
	"fmt"
	"os"
	"strings"
	"syscall"
	"time"

	"svoy/internal/proto"
	"svoy/internal/tun"
)

// platState holds Linux-specific state.
type platState struct {
	dev *tun.Device
}

func setMark(fd, mark int) error {
	return syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_MARK, mark)
}

// dialControl marks carrier sockets so policy routing sends them around the tunnel.
func (c *Client) dialControl() func(network, address string, rc syscall.RawConn) error {
	mark := c.cfg.FwMark
	return func(network, address string, rc syscall.RawConn) error {
		var serr error
		if mark != 0 {
			rc.Control(func(fd uintptr) { serr = setMark(int(fd), mark) })
		}
		return serr
	}
}

func (c *Client) platOpen() error {
	d, err := tun.Open(c.cfg.TunName)
	if err != nil {
		return err
	}
	if err := tun.Run("ip", "link", "set", "dev", d.Name, "mtu", fmt.Sprint(proto.DefaultMTU), "up"); err != nil {
		d.Close()
		return err
	}
	c.plat.dev = d
	c.tun = d
	return nil
}

func (c *Client) platClose() {
	if c.plat.dev != nil {
		c.plat.dev.Close()
	}
}

func (c *Client) platKillOn() error {
	if err := c.routesInstall(); err != nil {
		return err
	}
	if err := c.firewallInstall(); err != nil {
		c.routesRemove()
		return fmt.Errorf("firewall: %w", err)
	}
	go c.routeWatchdog()
	return nil
}

func (c *Client) platKillOff() {
	c.firewallRemove()
	c.routesRemove()
}

func (c *Client) platAddr(p4, p6 string, mtu int) error {
	if err := c.plat.dev.Configure(p4, p6, mtu); err != nil {
		return err
	}
	if c.cfg.KillSwitch {
		for _, fam := range c.families() {
			tun.RunQuiet("ip", fam, "route", "replace", "default", "dev", c.plat.dev.Name, "table", table)
		}
	}
	return nil
}

func (c *Client) platDNS(gw4, gw6 string) {
	dns := []string{gw4}
	if tun.HasIPv6() {
		dns = append(dns, gw6)
	}
	c.setDNS(dns)
}

func (c *Client) platDNSRestore() { c.restoreDNS() }

// --- routing / kill switch --------------------------------------------------

const table = "5356"

func (c *Client) routesInstall() error {
	mark := fmt.Sprintf("0x%x", c.cfg.FwMark)
	name := c.plat.dev.Name
	for _, fam := range c.families() {
		tun.RunQuiet("ip", fam, "rule", "del", "not", "fwmark", mark, "table", table)
		tun.RunQuiet("ip", fam, "rule", "del", "table", "main", "suppress_prefixlength", "0")
		if err := tun.Run("ip", fam, "route", "replace", "default", "dev", name, "table", table); err != nil {
			if fam == "-6" {
				continue // host without IPv6
			}
			return err
		}
		if err := tun.Run("ip", fam, "rule", "add", "not", "fwmark", mark, "table", table, "priority", "10000"); err != nil {
			return err
		}
		if err := tun.Run("ip", fam, "rule", "add", "table", "main", "suppress_prefixlength", "0", "priority", "9999"); err != nil {
			return err
		}
	}
	c.routesUp = true
	return nil
}

func (c *Client) families() []string {
	if tun.HasIPv6() {
		return []string{"-4", "-6"}
	}
	return []string{"-4"}
}

// firewallInstall is a second, routing-independent kill switch: only the
// tunnel, loopback and our own marked carrier sockets may send packets.
func (c *Client) firewallInstall() error {
	mark := fmt.Sprintf("0x%x", c.cfg.FwMark)
	for _, bin := range c.iptBins() {
		tun.RunQuiet(bin, "-D", "OUTPUT", "-j", "SVOY")
		tun.RunQuiet(bin, "-F", "SVOY")
		tun.RunQuiet(bin, "-X", "SVOY")
		cmds := [][]string{
			{"-N", "SVOY"},
			{"-A", "SVOY", "-o", "lo", "-j", "RETURN"},
			{"-A", "SVOY", "-o", c.plat.dev.Name, "-j", "RETURN"},
			{"-A", "SVOY", "-m", "mark", "--mark", mark, "-j", "RETURN"},
		}
		if c.cfg.AllowLAN && bin == "iptables" {
			for _, n := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16"} {
				cmds = append(cmds, []string{"-A", "SVOY", "-d", n, "-j", "RETURN"})
			}
		}
		cmds = append(cmds, []string{"-A", "SVOY", "-j", "DROP"}, []string{"-I", "OUTPUT", "1", "-j", "SVOY"})
		for _, a := range cmds {
			if err := tun.Run(append([]string{bin}, a...)...); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *Client) firewallRemove() {
	for _, bin := range c.iptBins() {
		tun.RunQuiet(bin, "-D", "OUTPUT", "-j", "SVOY")
		tun.RunQuiet(bin, "-F", "SVOY")
		tun.RunQuiet(bin, "-X", "SVOY")
	}
}

func (c *Client) iptBins() []string {
	if tun.HasIPv6() {
		return []string{"iptables", "ip6tables"}
	}
	return []string{"iptables"}
}

// routeWatchdog re-asserts the tunnel default route if anything removed it.
func (c *Client) routeWatchdog() {
	for !c.stopped() {
		c.sleep(time.Second)
		if c.stopped() {
			return
		}
		for _, fam := range c.families() {
			tun.RunQuiet("ip", fam, "route", "replace", "default", "dev", c.plat.dev.Name, "table", table)
		}
	}
}

func (c *Client) routesRemove() {
	mark := fmt.Sprintf("0x%x", c.cfg.FwMark)
	for _, fam := range c.families() {
		tun.RunQuiet("ip", fam, "rule", "del", "not", "fwmark", mark, "table", table)
		tun.RunQuiet("ip", fam, "rule", "del", "table", "main", "suppress_prefixlength", "0")
		tun.RunQuiet("ip", fam, "route", "flush", "table", table)
	}
	c.routesUp = false
}

func (c *Client) setDNS(servers []string) {
	if !c.cfg.SetDNS {
		return
	}
	bak := c.cfg.ResolvConf + ".svoy-backup"
	if _, err := os.Stat(bak); err != nil {
		if b, err := os.ReadFile(c.cfg.ResolvConf); err == nil {
			os.WriteFile(bak, b, 0644)
		}
	}
	var sb strings.Builder
	sb.WriteString("# written by svoy-client\n")
	for _, s := range servers {
		sb.WriteString("nameserver " + s + "\n")
	}
	os.WriteFile(c.cfg.ResolvConf, []byte(sb.String()), 0644)
}

func (c *Client) restoreDNS() {
	bak := c.cfg.ResolvConf + ".svoy-backup"
	if b, err := os.ReadFile(bak); err == nil {
		os.WriteFile(c.cfg.ResolvConf, b, 0644)
		os.Remove(bak)
	}
}
