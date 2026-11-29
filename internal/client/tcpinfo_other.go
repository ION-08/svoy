//go:build !linux || 386

package client

import "net"

// tcpBytesAcked is unavailable here; callers fall back to bytes written.
func tcpBytesAcked(net.Conn) (uint64, bool) { return 0, false }
