package server

import (
	"crypto/tls"
	"log"
	"os"
	"sync"
	"time"
)

// certReloader picks up renewed certificates (Let's Encrypt) without a
// restart, so renewals never interrupt VPN sessions.
type certReloader struct {
	certFile, keyFile string
	mu                sync.Mutex
	cert              *tls.Certificate
	mtime             time.Time
	checked           time.Time
}

func newCertReloader(certFile, keyFile string) (*certReloader, error) {
	r := &certReloader{certFile: certFile, keyFile: keyFile}
	if err := r.load(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *certReloader) load() error {
	c, err := tls.LoadX509KeyPair(r.certFile, r.keyFile)
	if err != nil {
		return err
	}
	st, _ := os.Stat(r.certFile)
	r.cert = &c
	if st != nil {
		r.mtime = st.ModTime()
	}
	return nil
}

func (r *certReloader) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if time.Since(r.checked) > time.Minute {
		r.checked = time.Now()
		if st, err := os.Stat(r.certFile); err == nil && st.ModTime() != r.mtime {
			if err := r.load(); err != nil {
				log.Printf("certificate reload failed (keeping old one): %v", err)
			} else {
				log.Printf("certificate reloaded")
			}
		}
	}
	return r.cert, nil
}
