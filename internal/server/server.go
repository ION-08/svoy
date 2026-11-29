// Package server implements the Svoy VPN server.
package server

import (
	"bufio"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"svoy/internal/proto"
	"svoy/internal/tun"
)

type Client struct {
	ID   uint32 `json:"id"`
	Name string `json:"name"`
	Key  string `json:"key"`  // hex, 32 bytes
	Host int    `json:"host"` // host number inside the tunnel subnets (2..250)
}

type Config struct {
	Listen       string   `json:"listen"`        // ":443"
	CertFile     string   `json:"cert_file"`     // TLS certificate (Let's Encrypt in production)
	KeyFile      string   `json:"key_file"`
	TunName      string   `json:"tun_name"`      // "svoy0"
	Net4         string   `json:"net4"`          // "10.77.0.0/24"
	Net6         string   `json:"net6"`          // "fd77::/64"
	MTU          int      `json:"mtu"`
	DNSUpstream  []string `json:"dns_upstream"`  // ["1.1.1.1:53"]
	DecoyDir     string   `json:"decoy_dir"`     // cover website
	SiteName     string   `json:"site_name"`     // cover site name, stored with sign-ups
	SignupFile   string   `json:"signup_file"`   // where cover-site sign-ups are appended (JSON lines)
	HTTPListen   string   `json:"http_listen"`   // ":80": redirect to HTTPS + ACME (Let's Encrypt) challenges
	StatusListen string   `json:"status_listen"` // "127.0.0.1:7070"
	SetupNAT     bool     `json:"setup_nat"`
	Clients      []Client `json:"clients"`
}

func LoadConfig(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c := &Config{Listen: ":443", TunName: "svoy0", Net4: "10.77.0.0/24", Net6: "fd77::/64",
		MTU: proto.DefaultMTU, StatusListen: "127.0.0.1:7070", SetupNAT: true, SignupFile: "/var/lib/svoy/signups.jsonl",
		DNSUpstream: []string{"1.1.1.1:53", "8.8.8.8:53"}}
	if err := json.Unmarshal(b, c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

type clientInfo struct {
	Client
	key []byte
	ip4 netip.Addr
	ip6 netip.Addr
}

type carrier struct {
	id       uint64
	conn     net.Conn
	out      chan []byte
	maxDown  uint64
	sentDown atomic.Uint64
	recvUp   atomic.Uint64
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

type session struct {
	id       [16]byte
	cl       *clientInfo
	mu       sync.Mutex
	carriers []*carrier
	rr       int
	lastSeen atomic.Int64
	bytesIn  atomic.Uint64
	bytesOut atomic.Uint64
	pending  [][]byte // packets waiting for a carrier with budget
}

type Server struct {
	cfg      *Config
	clients  map[uint32]*clientInfo
	tun      *tun.Device
	gw4, gw6 netip.Addr
	mu       sync.Mutex
	sessions map[[16]byte]*session
	byIP     map[netip.Addr]*session
	replay   map[[16]byte]time.Time
	decoy    *chanListener
	carrierN atomic.Uint64
	pp       proto.PadPolicy
	started  time.Time
}

func New(cfg *Config) (*Server, error) {
	s := &Server{cfg: cfg, clients: map[uint32]*clientInfo{}, sessions: map[[16]byte]*session{},
		byIP: map[netip.Addr]*session{}, replay: map[[16]byte]time.Time{},
		pp: proto.PadPolicy{MaxRandom: 48}, started: time.Now()}
	p4, err := netip.ParsePrefix(cfg.Net4)
	if err != nil {
		return nil, fmt.Errorf("net4: %w", err)
	}
	p6, err := netip.ParsePrefix(cfg.Net6)
	if err != nil {
		return nil, fmt.Errorf("net6: %w", err)
	}
	s.gw4 = hostAddr(p4, 1)
	s.gw6 = hostAddr(p6, 1)
	for _, c := range cfg.Clients {
		k, err := hex.DecodeString(c.Key)
		if err != nil || len(k) != 32 {
			return nil, fmt.Errorf("client %d: key must be 64 hex chars", c.ID)
		}
		if c.ID == 0 || c.ID >= 1<<24 {
			return nil, fmt.Errorf("client id must be 1..16777215")
		}
		if c.Host < 2 || c.Host > 250 {
			return nil, fmt.Errorf("client %d: host must be 2..250", c.ID)
		}
		s.clients[c.ID] = &clientInfo{Client: c, key: k, ip4: hostAddr(p4, c.Host), ip6: hostAddr(p6, c.Host)}
	}
	return s, nil
}

func hostAddr(p netip.Prefix, n int) netip.Addr {
	b := p.Masked().Addr().AsSlice()
	b[len(b)-1] = byte(n)
	a, _ := netip.AddrFromSlice(b)
	return a
}

func (s *Server) Run() error {
	certs, err := newCertReloader(s.cfg.CertFile, s.cfg.KeyFile)
	if err != nil {
		return fmt.Errorf("load certificate: %w", err)
	}
	if s.tun, err = tun.Open(s.cfg.TunName); err != nil {
		return err
	}
	p4, _ := netip.ParsePrefix(s.cfg.Net4)
	p6, _ := netip.ParsePrefix(s.cfg.Net6)
	if err := s.tun.Configure(fmt.Sprintf("%s/%d", s.gw4, p4.Bits()), fmt.Sprintf("%s/%d", s.gw6, p6.Bits()), s.cfg.MTU); err != nil {
		return err
	}
	if s.cfg.SetupNAT {
		if err := setupNAT(s.cfg.TunName, p4.String(), p6.String()); err != nil {
			return err
		}
	}
	go s.tunLoop()
	go s.dnsForwarder(s.gw4)
	if tun.HasIPv6() {
		go s.dnsForwarder(s.gw6)
	}
	go s.janitor()
	s.decoy = newChanListener()
	go func() {
		srv := &http.Server{Handler: s.decoyHandler(), ReadHeaderTimeout: 20 * time.Second, IdleTimeout: 60 * time.Second}
		srv.Serve(s.decoy)
	}()
	if s.cfg.StatusListen != "" {
		mux := http.NewServeMux()
		mux.HandleFunc("/signups", s.signupsHandler)
		mux.HandleFunc("/", s.statusHandler)
		go http.ListenAndServe(s.cfg.StatusListen, mux)
	}
	if s.cfg.HTTPListen != "" {
		go s.serveHTTP()
	}
	tcfg := &tls.Config{GetCertificate: certs.get, MinVersion: tls.VersionTLS12,
		NextProtos: []string{"http/1.1"}}
	tcpLn, err := net.Listen("tcp", s.cfg.Listen)
	if err != nil {
		return err
	}
	ln := &countListener{Listener: tcpLn, cfg: tcfg}
	log.Printf("svoy-server: listening on %s, tun %s %s %s, %d clients", s.cfg.Listen, s.tun.Name, s.gw4, s.gw6, len(s.clients))
	for {
		c, err := ln.Accept()
		if err != nil {
			// e.g. "too many open files": keep serving instead of exiting.
			log.Printf("accept: %v", err)
			time.Sleep(200 * time.Millisecond)
			continue
		}
		go s.handle(c)
	}
}

func setupNAT(dev, n4, n6 string) error {
	os.WriteFile("/proc/sys/net/ipv4/ip_forward", []byte("1"), 0644)
	os.WriteFile("/proc/sys/net/ipv6/conf/all/forwarding", []byte("1"), 0644)
	fams := []struct{ bin, net string }{{"iptables", n4}}
	if tun.HasIPv6() {
		fams = append(fams, struct{ bin, net string }{"ip6tables", n6})
	} else {
		log.Printf("warning: IPv6 disabled on this host; tunnel will carry IPv4 only")
	}
	for _, ipt := range fams {
		rules := [][]string{
			{"-t", "nat", "POSTROUTING", "-s", ipt.net, "!", "-o", dev, "-j", "MASQUERADE"},
			{"-t", "mangle", "FORWARD", "-i", dev, "-p", "tcp", "--tcp-flags", "SYN,RST", "SYN", "-j", "TCPMSS", "--clamp-mss-to-pmtu"},
			{"-t", "mangle", "FORWARD", "-o", dev, "-p", "tcp", "--tcp-flags", "SYN,RST", "SYN", "-j", "TCPMSS", "--clamp-mss-to-pmtu"},
			{"-t", "filter", "FORWARD", "-i", dev, "-j", "ACCEPT"},
			{"-t", "filter", "FORWARD", "-o", dev, "-m", "conntrack", "--ctstate", "RELATED,ESTABLISHED", "-j", "ACCEPT"},
		}
		for _, r := range rules {
			check := append([]string{ipt.bin, "-t", r[1], "-C"}, r[2:]...)
			if tun.Run(check...) == nil {
				continue
			}
			add := append([]string{ipt.bin, "-t", r[1], "-I"}, r[2:]...)
			if err := tun.Run(add...); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Server) handle(raw net.Conn) {
	raw.SetDeadline(time.Now().Add(15 * time.Second))
	br := bufio.NewReaderSize(raw, 4096)
	// Wait for the first bytes (TLS handshake happens here), then give the
	// rest of a HELLO only a short moment: a browser or scanner sending a
	// short request must get an immediate, ordinary website answer.
	hdr, err := br.Peek(1)
	if err == nil && hdr[0] != 0 {
		// HTTP and other text protocols start with a letter; our HELLO starts
		// with a zero byte (client ids < 2^24). Answer as a website at once.
		raw.SetDeadline(time.Time{})
		s.decoy.push(&prefixConn{Conn: raw, r: br})
		return
	}
	if err == nil {
		raw.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
		hdr, err = br.Peek(proto.HelloLen)
	}
	cl, h, reason := s.authenticate(hdr, err)
	if cl == nil {
		// Not one of ours: behave exactly like a website.
		raw.SetDeadline(time.Time{})
		if err == nil || errors.Is(err, io.EOF) || isTimeout(err) {
			s.decoy.push(&prefixConn{Conn: raw, r: br})
		} else {
			raw.Close()
		}
		_ = reason
		return
	}
	br.Discard(proto.HelloLen)
	if _, err := br.Discard(int(h.PadLen)); err != nil {
		raw.Close()
		return
	}
	var wl proto.Welcome
	copy(wl.IPv4[:], cl.ip4.AsSlice())
	copy(wl.IPv6[:], cl.ip6.AsSlice())
	wl.MTU = uint16(s.cfg.MTU)
	if err := proto.WriteWelcome(raw, cl.key, h.Nonce, &wl); err != nil {
		raw.Close()
		return
	}
	raw.SetDeadline(time.Time{})
	sess := s.attach(cl, h)
	c := &carrier{id: s.carrierN.Add(1), conn: raw, out: make(chan []byte, 1024),
		maxDown: uint64(h.MaxDown), done: make(chan struct{}), opened: time.Now()}
	if cc, ok := raw.(*tls.Conn); ok {
		if rc, ok := cc.NetConn().(*rawCount); ok {
			c.sentDown.Store(rc.wr.Load()) // exact bytes already on the wire (handshake + welcome)
		}
	}
	sess.mu.Lock()
	sess.carriers = append(sess.carriers, c)
	pend := sess.pending
	sess.pending = nil
	sess.mu.Unlock()
	go s.writer(c)
	for _, p := range pend {
		s.deliver(sess, p)
	}
	s.reader(sess, c, br)
	c.close()
	sess.mu.Lock()
	for i, x := range sess.carriers {
		if x == c {
			sess.carriers = append(sess.carriers[:i], sess.carriers[i+1:]...)
			break
		}
	}
	sess.mu.Unlock()
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

func (s *Server) authenticate(hdr []byte, perr error) (*clientInfo, *proto.Hello, string) {
	if perr != nil {
		return nil, nil, "short"
	}
	h, err := proto.ParseHelloHeader(hdr)
	if err != nil {
		return nil, nil, "parse"
	}
	cl := s.clients[h.UserID]
	if cl == nil {
		return nil, nil, "unknown user"
	}
	if err := proto.VerifyHello(hdr, cl.key, h); err != nil {
		return nil, nil, err.Error()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, seen := s.replay[h.Nonce]; seen {
		return nil, nil, "replay"
	}
	s.replay[h.Nonce] = time.Now()
	return cl, h, ""
}

func (s *Server) attach(cl *clientInfo, h *proto.Hello) *session {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := s.sessions[h.SessionID]
	if sess == nil || sess.cl.ID != cl.ID {
		sess = &session{id: h.SessionID, cl: cl}
		s.sessions[h.SessionID] = sess
		log.Printf("session %x: new for client %d (%s) -> %s %s", h.SessionID[:4], cl.ID, cl.Name, cl.ip4, cl.ip6)
	}
	// The newest session of a device owns its tunnel addresses.
	s.byIP[cl.ip4] = sess
	s.byIP[cl.ip6] = sess
	sess.lastSeen.Store(time.Now().UnixNano())
	return sess
}

func (s *Server) writer(c *carrier) {
	bw := bufio.NewWriterSize(c.conn, 32*1024)
	for {
		select {
		case b := <-c.out:
			c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if _, err := bw.Write(b); err != nil {
				c.close()
				return
			}
			if len(c.out) == 0 {
				if err := bw.Flush(); err != nil {
					c.close()
					return
				}
			}
		case <-c.done:
			return
		}
	}
}

func (s *Server) send(c *carrier, t byte, payload []byte) bool {
	f := proto.EncodeFrame(t, payload, s.pp)
	select {
	case c.out <- f:
		c.sentDown.Add(uint64(len(f) + 22)) // + TLS record overhead
		return true
	default:
		return false
	}
}

func (s *Server) reader(sess *session, c *carrier, br *bufio.Reader) {
	buf := make([]byte, proto.FrameBufSize)
	for {
		c.conn.SetReadDeadline(time.Now().Add(45 * time.Second))
		t, p, n, err := proto.ReadFrame(br, buf)
		if err != nil {
			return
		}
		c.recvUp.Add(uint64(n))
		sess.lastSeen.Store(time.Now().UnixNano())
		switch t {
		case proto.TData:
			if !s.srcAllowed(sess, p) {
				continue
			}
			sess.bytesIn.Add(uint64(len(p)))
			s.tun.Write(p)
		case proto.TPing:
			s.send(c, proto.TPong, append([]byte(nil), p...))
		case proto.TProbe:
			if len(p) < 4 {
				continue
			}
			want := int(binary.BigEndian.Uint32(p))
			if want > 256*1024 {
				want = 256 * 1024
			}
			for want > 0 {
				n := min(want, 8192)
				s.send(c, proto.TProbeReply, make([]byte, n))
				want -= n
			}
		case proto.TClose:
			return
		}
	}
}

func (s *Server) srcAllowed(sess *session, pkt []byte) bool {
	if len(pkt) < 20 {
		return false
	}
	switch pkt[0] >> 4 {
	case 4:
		a, _ := netip.AddrFromSlice(pkt[12:16])
		return a == sess.cl.ip4
	case 6:
		if len(pkt) < 40 {
			return false
		}
		a, _ := netip.AddrFromSlice(pkt[8:24])
		return a == sess.cl.ip6
	}
	return false
}

func dstOf(pkt []byte) (netip.Addr, bool) {
	if len(pkt) < 20 {
		return netip.Addr{}, false
	}
	switch pkt[0] >> 4 {
	case 4:
		a, _ := netip.AddrFromSlice(pkt[16:20])
		return a, true
	case 6:
		if len(pkt) < 40 {
			return netip.Addr{}, false
		}
		a, _ := netip.AddrFromSlice(pkt[24:40])
		return a, true
	}
	return netip.Addr{}, false
}

func (s *Server) tunLoop() {
	buf := make([]byte, 65536)
	for {
		n, err := s.tun.Read(buf)
		if err != nil {
			log.Fatalf("tun read: %v", err)
		}
		dst, ok := dstOf(buf[:n])
		if !ok {
			continue
		}
		s.mu.Lock()
		sess := s.byIP[dst]
		s.mu.Unlock()
		if sess == nil {
			continue
		}
		pkt := append([]byte(nil), buf[:n]...)
		s.deliver(sess, pkt)
	}
}

// deliver picks a live carrier that still has downstream budget.
func (s *Server) deliver(sess *session, pkt []byte) {
	sess.mu.Lock()
	cs := sess.carriers
	n := len(cs)
	start := sess.rr
	sess.rr++
	sess.mu.Unlock()
	for i := 0; i < n; i++ {
		c := cs[(start+i)%n]
		if c.closed.Load() {
			continue
		}
		if c.maxDown > 0 && c.sentDown.Load()+uint64(len(pkt))+64 > c.maxDown {
			continue
		}
		if s.send(c, proto.TData, pkt) {
			sess.bytesOut.Add(uint64(len(pkt)))
			return
		}
	}
	// No carrier has budget right now: hold the packet briefly for the next
	// connection instead of dropping it (drops make inner TCP back off hard).
	sess.mu.Lock()
	if len(sess.pending) < 1024 {
		sess.pending = append(sess.pending, pkt)
	}
	sess.mu.Unlock()
}

func (s *Server) janitor() {
	for range time.Tick(30 * time.Second) {
		s.mu.Lock()
		for k, t := range s.replay {
			if time.Since(t) > 2*proto.MaxSkew {
				delete(s.replay, k)
			}
		}
		for id, sess := range s.sessions {
			sess.mu.Lock()
			idle := len(sess.carriers) == 0 && time.Since(time.Unix(0, sess.lastSeen.Load())) > 10*time.Minute
			sess.mu.Unlock()
			if idle {
				delete(s.sessions, id)
				for ip, x := range s.byIP {
					if x == sess {
						delete(s.byIP, ip)
					}
				}
			}
		}
		s.mu.Unlock()
		signupMu.Lock()
		for ip, ts := range signupRate {
			if len(ts) == 0 || time.Since(ts[len(ts)-1]) > time.Hour {
				delete(signupRate, ip)
			}
		}
		signupMu.Unlock()
	}
}

type sessionStatus struct {
	Session  string `json:"session"`
	Client   uint32 `json:"client"`
	Name     string `json:"name"`
	Carriers int    `json:"carriers"`
	BytesIn  uint64 `json:"bytes_in"`
	BytesOut uint64 `json:"bytes_out"`
	LastSeen string `json:"last_seen"`
}

func (s *Server) statusHandler(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	var out []sessionStatus
	for _, sess := range s.sessions {
		sess.mu.Lock()
		out = append(out, sessionStatus{Session: hex.EncodeToString(sess.id[:4]), Client: sess.cl.ID, Name: sess.cl.Name,
			Carriers: len(sess.carriers), BytesIn: sess.bytesIn.Load(), BytesOut: sess.bytesOut.Load(),
			LastSeen: time.Unix(0, sess.lastSeen.Load()).UTC().Format(time.RFC3339)})
		sess.mu.Unlock()
	}
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"ok": true, "uptime_s": int(time.Since(s.started).Seconds()), "sessions": out})
}

// rawCount counts bytes on the TCP socket under TLS.
type rawCount struct {
	net.Conn
	wr atomic.Uint64
}

func (r *rawCount) Write(b []byte) (int, error) {
	n, err := r.Conn.Write(b)
	r.wr.Add(uint64(n))
	return n, err
}

type countListener struct {
	net.Listener
	cfg *tls.Config
}

func (l *countListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return tls.Server(&rawCount{Conn: c}, l.cfg), nil
}
