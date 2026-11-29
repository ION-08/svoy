//go:build linux && !386

package client

import (
	"encoding/binary"
	"net"
	"syscall"
	"unsafe"
)

// tcpBytesAcked returns how many bytes the peer has acknowledged on this
// TCP socket (tcpi_bytes_acked): what really got through, unlike bytes
// written into the kernel buffer.
func tcpBytesAcked(c net.Conn) (uint64, bool) {
	tc, ok := c.(*net.TCPConn)
	if !ok {
		return 0, false
	}
	rc, err := tc.SyscallConn()
	if err != nil {
		return 0, false
	}
	var buf [256]byte
	var res uint64
	var good bool
	rc.Control(func(fd uintptr) {
		l := uint32(len(buf))
		_, _, e := syscall.Syscall6(syscall.SYS_GETSOCKOPT, fd, syscall.IPPROTO_TCP, syscall.TCP_INFO,
			uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&l)), 0)
		if e == 0 && l >= 128 {
			res = binary.LittleEndian.Uint64(buf[120:128])
			good = true
		}
	})
	return res, good
}
