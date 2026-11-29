//go:build windows

// Package wintun is a minimal binding to wintun.dll (https://www.wintun.net)
// using only the standard library.
package wintun

import (
	"errors"
	"fmt"
	"sync"
	"syscall"
	"unsafe"
)

var (
	dll                                                                     *syscall.LazyDLL
	procCreateAdapter, procOpenAdapter, procCloseAdapter, procGetLUID       *syscall.LazyProc
	procStartSession, procEndSession, procGetReadWaitEvent                  *syscall.LazyProc
	procReceivePacket, procReleaseReceive, procAllocateSend, procSendPacket *syscall.LazyProc

	iphlp           = syscall.NewLazyDLL("iphlpapi.dll")
	procLuidToIndex = iphlp.NewProc("ConvertInterfaceLuidToIndex")
)

// Init selects the wintun.dll file (full path). Must be called before Open.
func Init(path string) {
	dll = syscall.NewLazyDLL(path)
	procCreateAdapter = dll.NewProc("WintunCreateAdapter")
	procOpenAdapter = dll.NewProc("WintunOpenAdapter")
	procCloseAdapter = dll.NewProc("WintunCloseAdapter")
	procGetLUID = dll.NewProc("WintunGetAdapterLUID")
	procStartSession = dll.NewProc("WintunStartSession")
	procEndSession = dll.NewProc("WintunEndSession")
	procGetReadWaitEvent = dll.NewProc("WintunGetReadWaitEvent")
	procReceivePacket = dll.NewProc("WintunReceivePacket")
	procReleaseReceive = dll.NewProc("WintunReleaseReceivePacket")
	procAllocateSend = dll.NewProc("WintunAllocateSendPacket")
	procSendPacket = dll.NewProc("WintunSendPacket")
}

const (
	errNoMoreItems    = syscall.Errno(259)
	errBufferOverflow = syscall.Errno(111)
	errHandleEOF      = syscall.Errno(38)
	ringCapacity      = 0x800000 // 8 MiB
)

// Load checks that wintun.dll can be loaded.
func Load() error {
	if dll == nil {
		return errors.New("wintun.Init not called")
	}
	return dll.Load()
}

type Device struct {
	adapter uintptr
	session uintptr
	event   syscall.Handle
	Name    string
	Index   uint32
	LUID    uint64

	rmu, wmu sync.Mutex
	closed   bool
	mu       sync.Mutex
}

// guid for the adapter so Windows treats it as the same network every time
// (no "new network" prompts, same firewall profile).
var adapterGUID = [16]byte{0x5a, 0x0e, 0x56, 0x53, 0x76, 0x6f, 0x79, 0x41, 0x8b, 0x2c, 0x53, 0x76, 0x6f, 0x79, 0x30, 0x31}

func utf16(s string) *uint16 { p, _ := syscall.UTF16PtrFromString(s); return p }

// Open creates (or reopens) the adapter and starts a packet session.
func Open(name, tunnelType string) (*Device, error) {
	if err := Load(); err != nil {
		return nil, fmt.Errorf("wintun.dll not found: %w", err)
	}
	// Remove a stale adapter of the same name left by a crash.
	if h, _, _ := procOpenAdapter.Call(uintptr(unsafe.Pointer(utf16(name)))); h != 0 {
		procCloseAdapter.Call(h)
	}
	h, _, err := procCreateAdapter.Call(uintptr(unsafe.Pointer(utf16(name))), uintptr(unsafe.Pointer(utf16(tunnelType))), uintptr(unsafe.Pointer(&adapterGUID[0])))
	if h == 0 {
		return nil, fmt.Errorf("WintunCreateAdapter: %v", err)
	}
	d := &Device{adapter: h, Name: name}
	procGetLUID.Call(h, uintptr(unsafe.Pointer(&d.LUID)))
	var idx uint32
	if r, _, _ := procLuidToIndex.Call(uintptr(unsafe.Pointer(&d.LUID)), uintptr(unsafe.Pointer(&idx))); r != 0 {
		procCloseAdapter.Call(h)
		return nil, fmt.Errorf("ConvertInterfaceLuidToIndex: %v", syscall.Errno(r))
	}
	d.Index = idx
	s, _, err := procStartSession.Call(h, ringCapacity)
	if s == 0 {
		procCloseAdapter.Call(h)
		return nil, fmt.Errorf("WintunStartSession: %v", err)
	}
	d.session = s
	ev, _, _ := procGetReadWaitEvent.Call(s)
	d.event = syscall.Handle(ev)
	return d, nil
}

// Read blocks until one IP packet arrives.
func (d *Device) Read(b []byte) (int, error) {
	d.rmu.Lock()
	defer d.rmu.Unlock()
	for {
		d.mu.Lock()
		if d.closed {
			d.mu.Unlock()
			return 0, errors.New("closed")
		}
		var size uint32
		p, _, err := procReceivePacket.Call(d.session, uintptr(unsafe.Pointer(&size)))
		d.mu.Unlock()
		if p != 0 {
			n := copy(b, unsafe.Slice((*byte)(unsafe.Pointer(p)), size))
			procReleaseReceive.Call(d.session, p)
			return n, nil
		}
		switch err {
		case errNoMoreItems:
			syscall.WaitForSingleObject(d.event, 250)
		case errHandleEOF:
			return 0, errors.New("closed")
		default:
			return 0, fmt.Errorf("WintunReceivePacket: %v", err)
		}
	}
}

// Write sends one IP packet to Windows.
func (d *Device) Write(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	d.wmu.Lock()
	defer d.wmu.Unlock()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return 0, errors.New("closed")
	}
	p, _, err := procAllocateSend.Call(d.session, uintptr(len(b)))
	if p == 0 {
		if err == errBufferOverflow {
			return len(b), nil // ring full: drop like a NIC would
		}
		return 0, fmt.Errorf("WintunAllocateSendPacket: %v", err)
	}
	copy(unsafe.Slice((*byte)(unsafe.Pointer(p)), len(b)), b)
	procSendPacket.Call(d.session, p)
	return len(b), nil
}

func (d *Device) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil
	}
	d.closed = true
	procEndSession.Call(d.session)
	procCloseAdapter.Call(d.adapter)
	return nil
}
