package server

import (
	"bufio"
	"strings"
	"errors"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"time"
)

// prefixConn replays bytes already buffered while checking for a HELLO.
type prefixConn struct {
	net.Conn
	r *bufio.Reader
}

func (p *prefixConn) Read(b []byte) (int, error) { return p.r.Read(b) }

// chanListener feeds non-VPN connections into an ordinary http.Server.
type chanListener struct{ ch chan net.Conn }

func newChanListener() *chanListener { return &chanListener{ch: make(chan net.Conn, 64)} }
func (l *chanListener) push(c net.Conn) {
	select {
	case l.ch <- c:
	default:
		c.Close()
	}
}
func (l *chanListener) Accept() (net.Conn, error) {
	c, ok := <-l.ch
	if !ok {
		return nil, errors.New("closed")
	}
	return c, nil
}
func (l *chanListener) Close() error   { return nil }
func (l *chanListener) Addr() net.Addr { return &net.TCPAddr{} }

func (s *Server) decoyHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/signup", s.signupPost)
	dir := s.cfg.DecoyDir
	if st, err := os.Stat(dir); dir != "" && err == nil && st.IsDir() {
		fs := http.FileServer(safeFS{http.Dir(dir)})
		mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "public, max-age=600")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
			fs.ServeHTTP(w, r)
		}))
	} else {
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write([]byte("<!doctype html><title>Welcome</title><h1>Welcome</h1><p>Site is under construction.</p>"))
		})
	}
	return mux
}

// dnsForwarder answers DNS on the tunnel gateway address by relaying to the
// upstream resolvers, so clients' DNS never leaves the tunnel.
func (s *Server) dnsForwarder(addr netip.Addr) {
	var pc *net.UDPConn
	var err error
	for i := 0; i < 50; i++ { // IPv6 address may need a moment to become usable
		pc, err = net.ListenUDP("udp", net.UDPAddrFromAddrPort(netip.AddrPortFrom(addr, 53)))
		if err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		log.Printf("dns forwarder %s: %v", addr, err)
		return
	}
	buf := make([]byte, 4096)
	for {
		n, from, err := pc.ReadFromUDP(buf)
		if err != nil {
			return
		}
		q := append([]byte(nil), buf[:n]...)
		go func() {
			for _, up := range s.cfg.DNSUpstream {
				c, err := net.DialTimeout("udp", up, 2*time.Second)
				if err != nil {
					continue
				}
				c.SetDeadline(time.Now().Add(3 * time.Second))
				c.Write(q)
				rb := make([]byte, 4096)
				rn, err := c.Read(rb)
				c.Close()
				if err == nil {
					pc.WriteToUDP(rb[:rn], from)
					return
				}
			}
		}()
	}
}

// safeFS hides dotfiles (.well-known excepted) and never lists directories.
type safeFS struct{ fs http.FileSystem }

func (f safeFS) Open(name string) (http.File, error) {
	for _, part := range strings.Split(name, "/") {
		if strings.HasPrefix(part, ".") && part != ".well-known" {
			return nil, os.ErrNotExist
		}
	}
	file, err := f.fs.Open(name)
	if err != nil {
		return nil, err
	}
	if st, err := file.Stat(); err == nil && st.IsDir() {
		idx, err := f.fs.Open(strings.TrimSuffix(name, "/") + "/index.html")
		if err != nil {
			file.Close()
			return nil, os.ErrNotExist
		}
		idx.Close()
	}
	return file, nil
}

// serveHTTP answers plain HTTP like a normal website: ACME challenges for
// certificate renewal, everything else redirected to HTTPS.
func (s *Server) serveHTTP() {
	acme := http.FileServer(http.Dir(s.cfg.DecoyDir))
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/.well-known/acme-challenge/") {
			acme.ServeHTTP(w, r)
			return
		}
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		http.Redirect(w, r, "https://"+host+r.URL.RequestURI(), http.StatusMovedPermanently)
	})
	srv := &http.Server{Addr: s.cfg.HTTPListen, Handler: h, ReadHeaderTimeout: 10 * time.Second}
	if err := srv.ListenAndServe(); err != nil {
		log.Printf("http listener %s: %v", s.cfg.HTTPListen, err)
	}
}
