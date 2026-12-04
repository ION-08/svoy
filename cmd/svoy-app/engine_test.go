package main

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestActivateRefresh(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	pubKeyB64 = base64.StdEncoding.EncodeToString(pub)
	key := strings.Repeat("ab", 32)
	ver := 1
	sign := func() (json.RawMessage, string) {
		raw := json.RawMessage(fmt.Sprintf(`{"version":%d,"servers":[{"id":"s1","name":"Сервер 1","host":"a.example","addr":"192.0.2.1:443","sni":"a.example"}],"issued":1}`, ver))
		return raw, base64.StdEncoding.EncodeToString(ed25519.Sign(priv, raw))
	}
	used := false
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q map[string]any
		json.NewDecoder(r.Body).Decode(&q)
		switch r.URL.Path {
		case "/api/v1/activate":
			if q["code"] != "ABC-123" || used {
				w.WriteHeader(400)
				w.Write([]byte(`{"error":"код недействителен"}`))
				return
			}
			used = true
			raw, sig := sign()
			fmt.Fprintf(w, `{"device_id":7,"key":"%s","config":%s,"sig":"%s"}`, key, raw, sig)
		case "/api/v1/config":
			k, _ := hex.DecodeString(key)
			m := hmac.New(sha256.New, k)
			fmt.Fprintf(m, "cfg|%v|%v", q["device_id"], int64(q["ts"].(float64)))
			if hex.EncodeToString(m.Sum(nil)) != q["mac"] {
				w.WriteHeader(403)
				w.Write([]byte(`{"error":"mac"}`))
				return
			}
			ver = 2
			raw, sig := sign()
			fmt.Fprintf(w, `{"config":%s,"sig":"%s"}`, raw, sig)
		}
	}))
	defer srv.Close()
	extraRoots = x509.NewCertPool()
	extraRoots.AddCert(srv.Certificate())
	addr := strings.TrimPrefix(srv.URL, "https://")
	// first endpoint dead, second works: fallback must happen.
	bootstrap = "example.com@127.0.0.1:1," + "example.com@" + addr
	adminHost, adminIP = "example.com", "127.0.0.1:1"

	e := &engine{dir: t.TempDir()}
	if err := e.activate("bad"); err == nil || !strings.Contains(err.Error(), "недействителен") {
		t.Fatalf("bad code: %v", err)
	}
	if err := e.activate("ABC-123"); err != nil {
		t.Fatal(err)
	}
	if e.st.DeviceID != 7 || e.st.cfg.Servers[0].Name != "Сервер 1" {
		t.Fatalf("state %+v", e.st)
	}
	// relays from config are tried first (unreachable 192.0.2.1) -> limit time
	bootstrap = "example.com@" + addr
	e.st.cfg.Servers[0].Addr = "127.0.0.1:1"
	t0 := time.Now()
	changed, err := e.refresh()
	if err != nil || !changed || e.st.cfg.Version != 2 {
		t.Fatalf("refresh changed=%v err=%v ver=%d", changed, err, e.st.cfg.Version)
	}
	t.Logf("refresh in %v", time.Since(t0))
	e2 := &engine{dir: e.dir}
	e2.load()
	if e2.st == nil || e2.st.cfg.Version != 2 {
		t.Fatal("reload failed")
	}
	// tampered config must be rejected
	e2.st.Config = []byte(strings.Replace(string(e2.st.Config), "Сервер 1", "Evil", 1))
	if _, err := verifyConfig(e2.st.Config, e2.st.Sig); err == nil {
		t.Fatal("tampered accepted")
	}
}

func TestNewerVersion(t *testing.T) {
	cases := []struct {
		r, l string
		want bool
	}{
		{"2026.12.4.2100", "2026.11.30.100", true},
		{"2026.11.30.100", "2026.11.30.100", false},
		{"2026.11.30.99", "2026.11.30.100", false},
		{"2026.12.4.2100", "dev", false},
	}
	for _, c := range cases {
		if got := newerVersion(c.r, c.l); got != c.want {
			t.Errorf("newerVersion(%q,%q)=%v", c.r, c.l, got)
		}
	}
}
