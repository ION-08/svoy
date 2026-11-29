//go:build linux

// Package tun opens a Linux TUN device and configures it with iproute2.
package tun

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"unsafe"
)

const (
	tunsetiff = 0x400454ca
	iffTun    = 0x0001
	iffNoPI   = 0x1000
)

type Device struct {
	*os.File
	Name string
}

// Open creates (or attaches to) TUN interface name.
func Open(name string) (*Device, error) {
	fd, err := syscall.Open("/dev/net/tun", syscall.O_RDWR|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("open /dev/net/tun: %w", err)
	}
	var req [40]byte
	copy(req[:16], name)
	*(*uint16)(unsafe.Pointer(&req[16])) = iffTun | iffNoPI
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), tunsetiff, uintptr(unsafe.Pointer(&req[0]))); e != 0 {
		syscall.Close(fd)
		return nil, fmt.Errorf("TUNSETIFF: %v", e)
	}
	got := strings.TrimRight(string(req[:16]), "\x00")
	return &Device{File: os.NewFile(uintptr(fd), "/dev/net/tun"), Name: got}, nil
}

// Run executes a command and returns a descriptive error.
func Run(args ...string) error {
	out, err := exec.Command(args[0], args[1:]...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// RunQuiet runs a command ignoring errors (used for cleanup).
func RunQuiet(args ...string) { _ = exec.Command(args[0], args[1:]...).Run() }

// Configure assigns addresses and MTU and brings the link up.
func (d *Device) Configure(v4cidr, v6cidr string, mtu int) error {
	if err := Run("ip", "link", "set", "dev", d.Name, "mtu", fmt.Sprint(mtu), "up"); err != nil {
		return err
	}
	// Never flush: removing the last address makes the kernel delete every
	// route through the device, which would open a path around the tunnel.
	if v4cidr != "" {
		if err := Run("ip", "addr", "replace", v4cidr, "dev", d.Name); err != nil {
			return err
		}
	}
	if v6cidr != "" && HasIPv6() {
		if err := Run("ip", "-6", "addr", "replace", v6cidr, "dev", d.Name, "nodad"); err != nil {
			log.Printf("warning: IPv6 on %s not configured: %v", d.Name, err)
		}
	}
	return nil
}

// HasIPv6 reports whether the kernel has IPv6 enabled.
func HasIPv6() bool {
	_, err := os.Stat("/proc/net/if_inet6")
	return err == nil
}
