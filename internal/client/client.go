package client

import (
	"crypto/tls"
	"maps"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"svoy/internal/proto"
)

type Status struct {
	State      string            `json:"state"` // connecting | connected | reconnecting | error | stopped
	Server     string            `json:"server,omitempty"`
	Since      string            `json:"since,omitempty"`
	Carriers   int               `json:"carriers"`
	RTTms      int               `json:"rtt_ms,omitempty"`
	BytesUp    uint64            `json:"bytes_up"`
	BytesDown  uint64            `json:"bytes_down"`
	MaxDown    int               `json:"conn_budget_down,omitempty"`
	MaxUp      int               `json:"conn_budget_up,omitempty"`
	Error      string            `json:"error,omitempty"`
	ServerErrs map[string]string `json:"server_errors,omitempty"`
	Blocking   bool              `json:"blocking_bypass"`
	Updated    string            `json:"updated"`
}

type Client struct {
	cfg *Config
	tun  tunDev
	plat platState
	pad proto.PadPolicy

	cur     atomic.Pointer[Session]
	lastErr atomic.Value

	mu          sync.Mutex
	learnedDown int
	learnedUp   int
	stalls      [][2]uint64

	caches   map[string]tls.ClientSessionCache
	status   Status
	routesUp bool
	stop     chan struct{}
	Events   chan string // human-readable events, optional consumer
}

func New(cfg *Config) *Client {
	return &Client{cfg: cfg, pad: proto.PadPolicy{MaxRandom: 32}, stop: make(chan struct{}), Events: make(chan string, 100)}
}

func (c *Client) logf(f string, a ...any) {
	msg := fmt.Sprintf(f, a...)
	log.Print(msg)
	select {
	case c.Events <- msg:
	default:
	}
}

func (c *Client) budgetDown() int {
	if c.cfg.MaxDown > 0 {
		return c.cfg.MaxDown
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.learnedDown
}

func (c *Client) budgetUp() int {
	if c.cfg.MaxUp > 0 {
		return c.cfg.MaxUp
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.learnedUp
}

func (c *Client) wantCarriers() int {
	n := c.cfg.Carriers
	if c.budgetDown() > 0 || c.budgetUp() > 0 {
		n += 6 // short-connection mode: many parallel short connections
	}
	return n
}

// tlsCache keeps TLS session tickets per server so new connections resume
// without re-sending the certificate (saves bytes and a round trip).
func (c *Client) tlsCache(name string) tls.ClientSessionCache {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.caches == nil {
		c.caches = map[string]tls.ClientSessionCache{}
	}
	if c.caches[name] == nil {
		c.caches[name] = tls.NewLRUClientSessionCache(64)
	}
	return c.caches[name]
}

// recordStall learns "freeze after N bytes" middleboxes: if connections keep
// dying at about the same byte count, rotate connections below it.
func (c *Client) recordStall(down, up uint64) {
	if !c.cfg.Adaptive {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stalls = append(c.stalls, [2]uint64{down, up})
	if len(c.stalls) > 6 {
		c.stalls = c.stalls[len(c.stalls)-6:]
	}
	if len(c.stalls) < 2 {
		return
	}
	consistent := func(dir int) (uint64, bool) {
		last := c.stalls[len(c.stalls)-2:]
		lo, hi := last[0][dir], last[0][dir]
		for _, s := range last {
			lo, hi = min(lo, s[dir]), max(hi, s[dir])
		}
		return lo, lo >= 6*1024 && hi <= lo*13/10
	}
	if lo, ok := consistent(0); ok && c.learnedDown == 0 {
		c.learnedDown = int(lo * 75 / 100)
		go c.logf("detected download freeze at ~%s per connection: switching to short connections (budget %s)", kb(lo), kb(uint64(c.learnedDown)))
	}
	if lo, ok := consistent(1); ok && c.learnedUp == 0 {
		c.learnedUp = int(lo * 75 / 100)
		go c.logf("detected upload freeze at ~%s per connection: switching to short connections (budget %s)", kb(lo), kb(uint64(c.learnedUp)))
	}
}

// tunDev is the OS packet device (Linux TUN, Windows Wintun).
type tunDev interface {
	Read([]byte) (int, error)
	Write([]byte) (int, error)
	Close() error
}

func (c *Client) tunWrite(p []byte) { c.tun.Write(p) }

// tunLoop sends everything the OS routes into the tunnel. With no live
// session the packets are dropped: nothing leaks around the tunnel.
func (c *Client) tunLoop() {
	buf := make([]byte, 65536)
	for {
		n, err := c.tun.Read(buf)
		if err != nil {
			return
		}
		s := c.cur.Load()
		if s == nil {
			continue
		}
		s.sendData(append([]byte(nil), buf[:n]...))
	}
}

// --- status -----------------------------------------------------------------

func (c *Client) setStatus(f func(s *Status)) {
	c.mu.Lock()
	f(&c.status)
	c.status.Updated = time.Now().UTC().Format(time.RFC3339)
	c.status.Blocking = c.routesUp
	c.status.MaxDown, c.status.MaxUp = c.learnedDown, c.learnedUp
	if c.cfg.MaxDown > 0 {
		c.status.MaxDown = c.cfg.MaxDown
	}
	if c.cfg.MaxUp > 0 {
		c.status.MaxUp = c.cfg.MaxUp
	}
	st := c.status
	c.mu.Unlock()
	if c.cfg.StatusFile != "" {
		os.MkdirAll(filepath.Dir(c.cfg.StatusFile), 0755)
		b, _ := json.MarshalIndent(st, "", "  ")
		tmp := c.cfg.StatusFile + ".tmp"
		os.WriteFile(tmp, b, 0644)
		os.Rename(tmp, c.cfg.StatusFile)
	}
}

// --- main loop ---------------------------------------------------------------

func (c *Client) Stop() { close(c.stop) }

func (c *Client) stopped() bool { return isClosed(c.stop) }

// Run connects and keeps the tunnel alive until Stop.
func (c *Client) Run() error {
	if err := c.platOpen(); err != nil {
		return err
	}
	if c.cfg.KillSwitch {
		if err := c.platKillOn(); err != nil {
			c.platClose()
			return fmt.Errorf("kill switch: %w", err)
		}
	}
	go c.tunLoop()
	defer func() {
		if s := c.cur.Load(); s != nil {
			s.Close()
		}
		c.platKillOff()
		c.platDNSRestore()
		c.platClose()
		c.setStatus(func(s *Status) { s.State = "stopped"; s.Carriers = 0 })
	}()

	backoff := time.Second
	for !c.stopped() {
		order := c.serverOrder()
		errs := map[string]string{}
		connectedAny := false
		// Round-robin: every server gets one attempt per round, so the user
		// sees the exact per-server error after the first round.
		for round := 1; round <= c.cfg.Attempts && !connectedAny && !c.stopped(); round++ {
			for _, srv := range order {
				if c.stopped() {
					return nil
				}
				c.setStatus(func(s *Status) {
					if s.State != "error" {
						s.State = "connecting"
					}
					s.Server = srv.Name
				})
				t0 := time.Now()
				sess, err := c.establish(srv)
				if err != nil {
					errs[srv.Name] = err.Error()
					c.logf("server %s attempt %d/%d failed: %v", srv.Name, round, c.cfg.Attempts, err)
					if len(errs) == len(order) {
						msg := "no server is reachable — internet is blocked by the kill switch until a server works"
						e := maps.Clone(errs)
						c.setStatus(func(s *Status) { s.State = "error"; s.Error = msg; s.ServerErrs = e; s.Carriers = 0 })
					}
					continue
				}
				connectedAny = true
				backoff = time.Second
				c.logf("CONNECTED via %s in %v (tunnel %s / %s)", srv.Name, time.Since(t0).Round(time.Millisecond),
					addrString(sess.wl.IPv4[:]), addrString(sess.wl.IPv6[:]))
				err = c.runSession(sess)
				if c.stopped() {
					return nil
				}
				c.logf("server %s lost: %v", srv.Name, err)
				c.setStatus(func(s *Status) { s.State = "reconnecting"; s.Error = err.Error() })
				break // re-rank servers and start a new round
			}
			if !connectedAny {
				c.sleep(time.Duration(round) * 500 * time.Millisecond)
			}
		}
		if !connectedAny {
			c.logf("ERROR: no server reachable; details: %v", errs)
			c.sleep(backoff)
			backoff = min(backoff*2, 15*time.Second)
		}
	}
	return nil
}

func (c *Client) sleep(d time.Duration) {
	select {
	case <-time.After(d):
	case <-c.stop:
	}
}

// serverOrder: manual = only the chosen server; auto/smart = by TCP RTT.
func (c *Client) serverOrder() []ServerEntry {
	if c.cfg.Mode == "manual" {
		for _, s := range c.cfg.Servers {
			if s.Name == c.cfg.Server {
				return []ServerEntry{s}
			}
		}
	}
	type res struct {
		s   ServerEntry
		rtt time.Duration
	}
	out := make([]res, len(c.cfg.Servers))
	var wg sync.WaitGroup
	for i, s := range c.cfg.Servers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i] = res{s, time.Hour}
			d := net.Dialer{Timeout: 2 * time.Second, Control: c.dialControl()}
			t0 := time.Now()
			if conn, err := d.Dial("tcp", s.Addr); err == nil {
				out[i].rtt = time.Since(t0)
				conn.Close()
			}
		}()
	}
	wg.Wait()
	sort.SliceStable(out, func(a, b int) bool { return out[a].rtt < out[b].rtt })
	r := make([]ServerEntry, len(out))
	for i := range out {
		r[i] = out[i].s
	}
	return r
}

// establish opens a session and proves it carries data both ways.
func (c *Client) establish(srv ServerEntry) (*Session, error) {
	s, err := newSession(c, srv)
	if err != nil {
		return nil, err
	}
	first, err := s.openCarrier()
	if err != nil {
		return nil, err
	}
	p4 := fmt.Sprintf("%s/24", addrString(s.wl.IPv4[:]))
	p6 := fmt.Sprintf("%s/64", addrString(s.wl.IPv6[:]))
	if err := c.platAddr(p4, p6, int(s.wl.MTU)); err != nil {
		s.Close()
		return nil, err
	}
	if err := s.verify(first); err != nil {
		if first.closed.Load() || isClosed(first.done) {
			c.recordStall(first.raw.rd.Load(), first.raw.wr.Load())
		}
		s.Close()
		return nil, err
	}
	return s, nil
}

func (c *Client) runSession(s *Session) error {
	gw := s.gw4()
	gw6 := s.wl.IPv6
	gw6[15] = 1
	c.platDNS(addrString(gw[:]), addrString(gw6[:]))
	c.cur.Store(s)
	since := time.Now()
	c.setStatus(func(st *Status) {
		st.State = "connected"
		st.Server = s.srv.Name
		st.Since = since.UTC().Format(time.RFC3339)
		st.Error = ""
		st.ServerErrs = nil
	})
	go s.maintain()
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	defer func() {
		c.cur.CompareAndSwap(s, nil)
		s.Close()
	}()
	for {
		select {
		case err := <-s.fail:
			return err
		case <-c.stop:
			return errors.New("stopped")
		case <-tick.C:
			c.setStatus(func(st *Status) {
				st.Carriers = s.carrierCount()
				st.RTTms = int(s.rttEstimate().Milliseconds())
				st.BytesUp, st.BytesDown = s.bytesUp.Load(), s.bytesDown.Load()
			})
		}
	}
}

// Status returns a snapshot of the current state.
func (c *Client) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := c.status
	st.Blocking = c.routesUp
	return st
}
