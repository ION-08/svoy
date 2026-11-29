package client

import (
	"bufio"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"svoy/internal/proto"
)

// countConn counts raw TCP bytes below TLS, which is what middleboxes count.
type countConn struct {
	net.Conn
	rd, wr atomic.Uint64
}

func (c *countConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	c.rd.Add(uint64(n))
	return n, err
}
func (c *countConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	c.wr.Add(uint64(n))
	return n, err
}

type carrier struct {
	id       int
	raw      *countConn
	conn     net.Conn
	out      chan []byte
	lastRecv atomic.Int64
	lastPing atomic.Int64 // send time of the oldest unanswered ping, 0 if none
	rtt      atomic.Int64
	qUp      atomic.Uint64 // bytes handed to this connection for upload (incl. handshake)
	draining atomic.Bool
	closed   atomic.Bool
	done     chan struct{}
	opened   time.Time
}

func (c *carrier) close() {
	if c.closed.CompareAndSwap(false, true) {
		close(c.done)
		c.conn.Close()
	}
}

// Session is one logical tunnel to one server, carried by several short
// TLS connections ("carriers") that are replaced as needed.
type Session struct {
	cl      *Client
	srv     ServerEntry
	id      [16]byte
	tlsConf *tls.Config
	wl      *proto.Welcome

	mu       sync.Mutex
	carriers []*carrier
	rr       int
	nextID   int
	dialing  int
	dialFail int
	lastOK   time.Time
	dialOK   time.Time // last successful new connection

	probeGot  atomic.Int64
	icmpOK    chan struct{}
	icmpID    uint16
	fail      chan error
	failOnce  sync.Once
	closed    chan struct{}
	bytesUp   atomic.Uint64
	bytesDown atomic.Uint64
	pending   [][]byte
}

func newSession(cl *Client, srv ServerEntry) (*Session, error) {
	s := &Session{cl: cl, srv: srv, icmpOK: make(chan struct{}, 1), fail: make(chan error, 1), closed: make(chan struct{})}
	rand.Read(s.id[:])
	var idb [2]byte
	rand.Read(idb[:])
	s.icmpID = binary.BigEndian.Uint16(idb[:])
	s.tlsConf = &tls.Config{ServerName: srv.SNI, MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1"},
		ClientSessionCache: cl.tlsCache(srv.Name)}
	if s.tlsConf.ServerName == "" {
		h, _, _ := net.SplitHostPort(srv.Addr)
		s.tlsConf.ServerName = h
	}
	if srv.CAFile != "" {
		pem, err := os.ReadFile(srv.CAFile)
		if err != nil {
			return nil, err
		}
		pool, _ := x509.SystemCertPool()
		if pool == nil {
			pool = x509.NewCertPool()
		}
		pool.AppendCertsFromPEM(pem)
		s.tlsConf.RootCAs = pool
	}
	return s, nil
}

func (s *Session) dialer() *net.Dialer {
	return &net.Dialer{Timeout: 3 * time.Second, Control: s.cl.dialControl()}
}

// openCarrier dials, completes TLS and the SVP handshake.
func (s *Session) openCarrier() (*carrier, error) {
	tcp, err := s.dialer().Dial("tcp", s.srv.Addr)
	if err != nil {
		return nil, fmt.Errorf("TCP connect to %s: %w", s.srv.Addr, err)
	}
	cc := &countConn{Conn: tcp}
	tc := tls.Client(cc, s.tlsConf)
	tc.SetDeadline(time.Now().Add(8 * time.Second))
	if err := tc.Handshake(); err != nil {
		tc.Close()
		return nil, fmt.Errorf("TLS handshake with %s: %w", s.srv.Addr, err)
	}
	h := &proto.Hello{UserID: s.cl.cfg.ClientID, SessionID: s.id, MaxDown: uint32(s.cl.budgetDown())}
	if err := proto.WriteHello(tc, s.cl.cfg.key, h); err != nil {
		tc.Close()
		return nil, fmt.Errorf("send hello: %w", err)
	}
	br := bufio.NewReaderSize(tc, 64*1024)
	wl, err := proto.ReadWelcome(br, s.cl.cfg.key, h.Nonce)
	if err != nil {
		tc.Close()
		if isTimeout(err) {
			return nil, fmt.Errorf("no answer after TLS handshake from %s (connection frozen or not our server)", s.srv.Addr)
		}
		return nil, err
	}
	tc.SetDeadline(time.Time{})
	s.mu.Lock()
	if s.wl == nil {
		s.wl = wl
	}
	s.nextID++
	c := &carrier{id: s.nextID, raw: cc, conn: tc, out: make(chan []byte, 1024), done: make(chan struct{}), opened: time.Now()}
	c.lastRecv.Store(time.Now().UnixNano())
	c.qUp.Store(cc.wr.Load())
	s.carriers = append(s.carriers, c)
	s.mu.Unlock()
	go s.writer(c)
	go s.reader(c, br)
	go s.flushPending()
	return c, nil
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

func (s *Session) writer(c *carrier) {
	bw := bufio.NewWriterSize(c.conn, 32*1024)
	for {
		select {
		case b := <-c.out:
			c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if _, err := bw.Write(b); err != nil {
				s.dropCarrier(c, "write: "+err.Error())
				return
			}
			if len(c.out) == 0 {
				if err := bw.Flush(); err != nil {
					s.dropCarrier(c, "write: "+err.Error())
					return
				}
			}
		case <-c.done:
			return
		}
	}
}

func (s *Session) reader(c *carrier, br *bufio.Reader) {
	buf := make([]byte, proto.FrameBufSize)
	for {
		t, p, n, err := proto.ReadFrame(br, buf)
		if err != nil {
			s.dropCarrier(c, "read: "+err.Error())
			return
		}
		c.lastRecv.Store(time.Now().UnixNano())
		s.bytesDown.Add(uint64(n))
		switch t {
		case proto.TData:
			if s.isICMPReply(p) {
				select {
				case s.icmpOK <- struct{}{}:
				default:
				}
				continue
			}
			s.cl.tunWrite(p)
		case proto.TPong:
			if len(p) >= 8 {
				sent := int64(binary.BigEndian.Uint64(p))
				c.rtt.Store(time.Now().UnixNano() - sent)
			}
			c.lastPing.Store(0)
		case proto.TProbeReply:
			s.probeGot.Add(int64(len(p)))
		}
	}
}

func (s *Session) dropCarrier(c *carrier, why string) {
	if c.closed.Load() {
		return
	}
	c.close()
	s.mu.Lock()
	for i, x := range s.carriers {
		if x == c {
			s.carriers = append(s.carriers[:i], s.carriers[i+1:]...)
			break
		}
	}
	s.mu.Unlock()
	if !isClosed(s.closed) {
		s.cl.logf("carrier %d closed after %s down / %s up: %s", c.id, kb(c.raw.rd.Load()), kb(c.raw.wr.Load()), why)
	}
}

func isClosed(ch chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func kb(n uint64) string { return fmt.Sprintf("%.1fKB", float64(n)/1024) }

func (s *Session) enqueue(c *carrier, t byte, p []byte) bool {
	f := proto.EncodeFrame(t, p, s.cl.pad)
	select {
	case c.out <- f:
		s.bytesUp.Add(uint64(len(f)))
		c.qUp.Add(uint64(len(f) + 22))
		return true
	default:
		return false
	}
}

// sendData sends an IP packet on a carrier that still has upload budget.
func (s *Session) sendData(pkt []byte) bool {
	up := uint64(s.cl.budgetUp())
	s.mu.Lock()
	cs := append([]*carrier(nil), s.carriers...)
	start := s.rr
	s.rr++
	s.mu.Unlock()
	for i := range cs {
		c := cs[(start+i)%len(cs)]
		if c.closed.Load() || c.draining.Load() {
			continue
		}
		if up > 0 && c.qUp.Load()+uint64(len(pkt))+128 > up {
			continue
		}
		if s.enqueue(c, proto.TData, pkt) {
			return true
		}
	}
	// Hold until a fresh connection opens instead of dropping.
	s.mu.Lock()
	if len(s.pending) < 1024 {
		s.pending = append(s.pending, pkt)
	}
	s.mu.Unlock()
	return false
}

func (s *Session) flushPending() {
	s.mu.Lock()
	p := s.pending
	s.pending = nil
	s.mu.Unlock()
	for _, pkt := range p {
		s.sendData(pkt)
	}
}

func (s *Session) fatal(err error) {
	s.failOnce.Do(func() { s.fail <- err })
}

func (s *Session) Close() {
	if isClosed(s.closed) {
		return
	}
	close(s.closed)
	s.mu.Lock()
	cs := s.carriers
	s.carriers = nil
	s.mu.Unlock()
	for _, c := range cs {
		s.enqueue(c, proto.TClose, nil)
		time.AfterFunc(200*time.Millisecond, c.close)
	}
}

// --- verification ---------------------------------------------------------

// verify proves the tunnel moves real data both ways: a bulk probe through
// the session and an ICMP echo through the server's IP stack.
func (s *Session) verify(c *carrier) error {
	size := 12 * 1024
	if d := s.cl.budgetDown(); d > 0 && size > d/3 {
		size = d / 3
	}
	upFill := size / 2
	if u := s.cl.budgetUp(); u > 0 && upFill > u/3 {
		upFill = u / 3
	}
	req := make([]byte, 4+upFill)
	binary.BigEndian.PutUint32(req, uint32(size))
	rand.Read(req[4:])
	s.probeGot.Store(0)
	if !s.enqueue(c, proto.TProbe, req) {
		return errors.New("probe: queue full")
	}
	deadline := time.Now().Add(6 * time.Second)
	for s.probeGot.Load() < int64(size) {
		if time.Now().After(deadline) {
			return fmt.Errorf("data check failed: got %d of %d bytes back through the tunnel", s.probeGot.Load(), size)
		}
		if c.closed.Load() {
			return errors.New("data check failed: connection closed during check")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// ICMP echo to the tunnel gateway, through the server's kernel.
	for i := 0; i < 3; i++ {
		s.enqueue(c, proto.TData, s.icmpEcho(uint16(i)))
		select {
		case <-s.icmpOK:
			return nil
		case <-time.After(1500 * time.Millisecond):
		}
	}
	return errors.New("IP check failed: no reply from tunnel gateway")
}

func (s *Session) gw4() [4]byte {
	ip := s.wl.IPv4
	ip[3] = 1
	return ip
}

func (s *Session) icmpEcho(seq uint16) []byte {
	payload := make([]byte, 32)
	rand.Read(payload)
	icmp := make([]byte, 8+len(payload))
	icmp[0] = 8
	binary.BigEndian.PutUint16(icmp[4:], s.icmpID)
	binary.BigEndian.PutUint16(icmp[6:], seq)
	copy(icmp[8:], payload)
	binary.BigEndian.PutUint16(icmp[2:], csum(icmp))
	ip := make([]byte, 20+len(icmp))
	ip[0] = 0x45
	binary.BigEndian.PutUint16(ip[2:], uint16(len(ip)))
	ip[8] = 64
	ip[9] = 1
	copy(ip[12:16], s.wl.IPv4[:])
	g := s.gw4()
	copy(ip[16:20], g[:])
	binary.BigEndian.PutUint16(ip[10:], csum(ip[:20]))
	copy(ip[20:], icmp)
	return ip
}

func (s *Session) isICMPReply(p []byte) bool {
	if len(p) < 28 || p[0]>>4 != 4 || p[9] != 1 {
		return false
	}
	ihl := int(p[0]&0x0f) * 4
	if len(p) < ihl+8 || p[ihl] != 0 {
		return false
	}
	g := s.gw4()
	return [4]byte(p[12:16]) == g && binary.BigEndian.Uint16(p[ihl+4:]) == s.icmpID
}

func csum(b []byte) uint16 {
	var sum uint32
	for i := 0; i+1 < len(b); i += 2 {
		sum += uint32(b[i])<<8 | uint32(b[i+1])
	}
	if len(b)%2 == 1 {
		sum += uint32(b[len(b)-1]) << 8
	}
	for sum>>16 != 0 {
		sum = sum&0xffff + sum>>16
	}
	return ^uint16(sum)
}

// --- maintenance -----------------------------------------------------------

// maintain keeps enough healthy carriers alive and detects stalls.
func (s *Session) maintain() {
	stall := time.Duration(s.cl.cfg.StallMs) * time.Millisecond
	ping := time.Duration(s.cl.cfg.PingMs) * time.Millisecond
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	lastPing := time.Now()
	for {
		select {
		case <-s.closed:
			return
		case <-tick.C:
		}
		now := time.Now()
		s.mu.Lock()
		cs := append([]*carrier(nil), s.carriers...)
		s.mu.Unlock()
		active := 0
		down, up := uint64(s.cl.budgetDown()), uint64(s.cl.budgetUp())
		for _, c := range cs {
			if c.closed.Load() {
				continue
			}
			// Stall: an unanswered ping and nothing received for `stall`.
			lp := c.lastPing.Load()
			if lp != 0 && now.Sub(time.Unix(0, lp)) > stall && now.Sub(time.Unix(0, c.lastRecv.Load())) > stall {
				up := c.raw.wr.Load()
				if a, ok := tcpBytesAcked(c.raw.Conn); ok {
					up = a
				}
				s.cl.recordStall(c.raw.rd.Load(), up)
				s.dropCarrier(c, fmt.Sprintf("no progress for %v (stalled without FIN/RST)", stall))
				continue
			}
			// Rotate before a known budget is reached.
			if !c.draining.Load() && ((down > 0 && c.raw.rd.Load() > down*6/10) || (up > 0 && c.qUp.Load() > up*6/10)) {
				c.draining.Store(true)
				cc := c
				time.AfterFunc(5*time.Second, func() { s.dropCarrier(cc, "rotated (budget)") })
			}
			// A drained connection that went quiet has nothing more to give.
			if c.draining.Load() && now.Sub(time.Unix(0, c.lastRecv.Load())) > 700*time.Millisecond {
				s.dropCarrier(c, "rotated (drained)")
				continue
			}
			if !c.draining.Load() {
				active++
			}
		}
		if now.Sub(lastPing) >= ping {
			lastPing = now
			for _, c := range cs {
				if c.closed.Load() || c.draining.Load() {
					continue
				}
				var b [8]byte
				binary.BigEndian.PutUint64(b[:], uint64(now.UnixNano()))
				c.lastPing.CompareAndSwap(0, now.UnixNano())
				s.enqueue(c, proto.TPing, b[:])
			}
		}
		want := s.cl.wantCarriers()
		s.mu.Lock()
		need := want - active - s.dialing
		if active > 0 {
			s.lastOK = now
		}
		lastOK := s.lastOK
		if s.dialOK.After(lastOK) {
			lastOK = s.dialOK // fresh connections still open: rotating, not dead
		}
		dialFail := s.dialFail
		s.mu.Unlock()
		for i := 0; i < need; i++ {
			s.mu.Lock()
			s.dialing++
			s.mu.Unlock()
			go func() {
				_, err := s.openCarrier()
				s.mu.Lock()
				s.dialing--
				if err != nil {
					s.dialFail++
				} else {
					s.dialFail = 0
					s.dialOK = time.Now()
				}
				s.mu.Unlock()
				if err != nil {
					s.cl.logf("reconnect failed: %v", err)
					s.cl.lastErr.Store(err.Error())
				}
			}()
		}
		// Session is dead if nothing worked for a while.
		if active == 0 && (now.Sub(lastOK) > stall+2*time.Second || dialFail >= 3) {
			msg := "all connections to the server stopped passing data"
			if e, _ := s.cl.lastErr.Load().(string); e != "" {
				msg += ": " + e
			}
			s.fatal(errors.New(msg))
			return
		}
	}
}

// rttEstimate returns the best carrier RTT.
func (s *Session) rttEstimate() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	var best int64
	for _, c := range s.carriers {
		if r := c.rtt.Load(); r > 0 && (best == 0 || r < best) {
			best = r
		}
	}
	return time.Duration(best)
}

func (s *Session) carrierCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.carriers)
}

func addrString(b []byte) string {
	a, _ := netip.AddrFromSlice(b)
	return a.String()
}
