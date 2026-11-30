//go:build ios || android

// Package svoycore is the shared core for the phone apps (gomobile bind).
// Exported API uses only gomobile-friendly types.
package svoycore

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"svoy/internal/client"
)

var (
	pubKeyB64 = "U4DKAmsfcQj0fMalPCvLWWemZGVuWz6HKy5SDT6/c98="
	adminHost = "sync.codix.info"
	adminIP   = "212.43.150.98:443"
	bootstrap = "cybergamehub.sbs@95.59.26.93:443,arcadeblocks.online@95.59.26.92:443"
	version   = "1.0"
)

type srvCfg struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	Host    string  `json:"host"`
	Addr    string  `json:"addr"`
	SNI     string  `json:"sni"`
	Country string  `json:"country,omitempty"`
	City    string  `json:"city,omitempty"`
	Lat     float64 `json:"lat,omitempty"`
	Lon     float64 `json:"lon,omitempty"`
}

type appCfg struct {
	Version int      `json:"version"`
	Servers []srvCfg `json:"servers"`
}

// State is what the app stores (App Group / SharedPreferences).
type state struct {
	DeviceID uint32 `json:"device_id"`
	Key      string `json:"key"`
	Config   []byte `json:"config"`
	Sig      string `json:"sig"`
	Mode     string `json:"mode"`
	Server   string `json:"server"`
	cfg      appCfg
}

func verify(raw []byte, sig string) (appCfg, error) {
	var c appCfg
	pk, _ := base64.StdEncoding.DecodeString(pubKeyB64)
	s, err := base64.StdEncoding.DecodeString(sig)
	if err != nil || len(pk) != ed25519.PublicKeySize || !ed25519.Verify(pk, raw, s) {
		return c, errors.New("подпись списка серверов неверна")
	}
	if err := json.Unmarshal(raw, &c); err != nil || len(c.Servers) == 0 {
		return c, errors.New("список серверов повреждён")
	}
	return c, nil
}

func parse(stateJSON string) (*state, error) {
	var st state
	if err := json.Unmarshal([]byte(stateJSON), &st); err != nil || st.DeviceID == 0 {
		return nil, errors.New("устройство не активировано")
	}
	c, err := verify(st.Config, st.Sig)
	if err != nil {
		return nil, err
	}
	st.cfg = c
	return &st, nil
}

func (st *state) json() string { b, _ := json.Marshal(st); return string(b) }

// ---- admin API with fallbacks (VPN servers relay, direct IP, CDN) ----

type endpoint struct{ host, addr, tag string }

func endpoints(st *state) []endpoint {
	var eps []endpoint
	seen := map[string]bool{}
	add := func(e endpoint) {
		if k := e.host + e.addr; !seen[k] {
			seen[k] = true
			eps = append(eps, e)
		}
	}
	if st != nil {
		for _, s := range st.cfg.Servers {
			h := s.SNI
			if h == "" {
				h = s.Host
			}
			add(endpoint{h, s.Addr, s.Name})
		}
	}
	for _, b := range strings.Split(bootstrap, ",") {
		if h, a, ok := strings.Cut(b, "@"); ok {
			add(endpoint{h, a, h})
		}
	}
	add(endpoint{adminHost, adminIP, "admin"})
	add(endpoint{adminHost, "", "cdn"})
	return eps
}

func call(st *state, path string, req, resp any) error {
	body, _ := json.Marshal(req)
	var errs []string
	for _, ep := range endpoints(st) {
		d := &net.Dialer{Timeout: 5 * time.Second}
		tr := &http.Transport{TLSClientConfig: &tls.Config{ServerName: ep.host, MinVersion: tls.VersionTLS12},
			DialContext: func(ctx context.Context, n, a string) (net.Conn, error) {
				if ep.addr != "" {
					a = ep.addr
				}
				return d.DialContext(ctx, "tcp4", a)
			}}
		hc := &http.Client{Transport: tr, Timeout: 15 * time.Second}
		r, _ := http.NewRequest("POST", "https://"+ep.host+path, bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		res, err := hc.Do(r)
		if err != nil {
			errs = append(errs, ep.tag+": нет связи")
			continue
		}
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		res.Body.Close()
		var ae struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(b, &ae) == nil && ae.Error != "" {
			return errors.New(ae.Error)
		}
		if res.StatusCode != 200 || json.Unmarshal(b, resp) != nil {
			errs = append(errs, fmt.Sprintf("%s: HTTP %d", ep.tag, res.StatusCode))
			continue
		}
		return nil
	}
	return fmt.Errorf("нет связи с сервером управления (%s)", strings.Join(errs, "; "))
}

type cfgResp struct {
	DeviceID uint32          `json:"device_id"`
	Key      string          `json:"key"`
	Config   json.RawMessage `json:"config"`
	Sig      string          `json:"sig"`
}

// Activate exchanges an invite code for device credentials. Returns state JSON.
func Activate(code, deviceName, platform string) (string, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return "", errors.New("введите код")
	}
	// Accept a pasted invite link (…?code=XXX or …/XXX) and Cyrillic look-alikes typed on a Russian keyboard.
	if i := strings.LastIndex(code, "code="); i >= 0 {
		code = code[i+5:]
		if j := strings.IndexAny(code, "&# "); j >= 0 {
			code = code[:j]
		}
	} else if strings.HasPrefix(code, "http") {
		code = code[strings.LastIndex(strings.TrimRight(code, "/"), "/")+1:]
		code = strings.TrimRight(code, "/")
	}
	cands := []string{code}
	if lat := strings.NewReplacer("А", "A", "В", "B", "С", "C", "Е", "E", "Н", "H", "К", "K", "М", "M", "О", "O", "Р", "P", "Т", "T", "Х", "X", "У", "Y",
		"а", "a", "с", "c", "е", "e", "о", "o", "р", "p", "х", "x", "у", "y", "к", "k").Replace(code); lat != code {
		cands = append(cands, lat)
	}
	var r cfgResp
	var err error
	for _, cd := range cands {
		if err = call(nil, "/api/v1/activate", map[string]any{"code": cd, "platform": platform, "device_name": deviceName}, &r); err == nil {
			break
		}
	}
	if err != nil {
		return "", err
	}
	c, err := verify(r.Config, r.Sig)
	if err != nil {
		return "", err
	}
	if k, err := hex.DecodeString(r.Key); err != nil || len(k) != 32 || r.DeviceID == 0 {
		return "", errors.New("сервер вернул неверные данные устройства")
	}
	st := &state{DeviceID: r.DeviceID, Key: r.Key, Config: r.Config, Sig: r.Sig, Mode: "smart", cfg: c}
	return st.json(), nil
}

// Refresh downloads a newer signed server list. Returns the (maybe updated) state JSON.
func Refresh(stateJSON string) (string, error) {
	st, err := parse(stateJSON)
	if err != nil {
		return "", err
	}
	ts := time.Now().Unix()
	k, _ := hex.DecodeString(st.Key)
	m := hmac.New(sha256.New, k)
	fmt.Fprintf(m, "cfg|%d|%d", st.DeviceID, ts)
	var r cfgResp
	if err := call(st, "/api/v1/config", map[string]any{"device_id": st.DeviceID, "ts": ts, "mac": hex.EncodeToString(m.Sum(nil))}, &r); err != nil {
		return "", err
	}
	c, err := verify(r.Config, r.Sig)
	if err != nil {
		return "", err
	}
	if c.Version >= st.cfg.Version {
		st.Config, st.Sig, st.cfg = r.Config, r.Sig, c
	}
	return st.json(), nil
}

// SetMode returns state JSON with a new server-selection mode.
func SetMode(stateJSON, mode, server string) (string, error) {
	st, err := parse(stateJSON)
	if err != nil {
		return "", err
	}
	st.Mode, st.Server = mode, server
	return st.json(), nil
}

// Info returns JSON for the UI: {"device_id","mode","server","config_version","servers":[...]}.
func Info(stateJSON string) string {
	st, err := parse(stateJSON)
	if err != nil {
		b, _ := json.Marshal(map[string]string{"error": err.Error()})
		return string(b)
	}
	type si struct {
		Name    string  `json:"name"`
		IP      string  `json:"ip"`
		Country string  `json:"country"`
		City    string  `json:"city,omitempty"`
		Lat     float64 `json:"lat,omitempty"`
		Lon     float64 `json:"lon,omitempty"`
	}
	var ss []si
	for _, s := range st.cfg.Servers {
		ip, _, _ := net.SplitHostPort(s.Addr)
		ss = append(ss, si{s.Name, ip, strings.ToUpper(s.Country), s.City, s.Lat, s.Lon})
	}
	b, _ := json.Marshal(map[string]any{"device_id": st.DeviceID, "mode": st.Mode, "server": st.Server,
		"config_version": st.cfg.Version, "servers": ss, "version": version})
	return string(b)
}

// Ping measures TCP connect time to every server: JSON {"name": ms, ...} (-1 = unreachable).
func Ping(stateJSON string) string {
	st, err := parse(stateJSON)
	if err != nil {
		return "{}"
	}
	out := map[string]int{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, s := range st.cfg.Servers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			t0 := time.Now()
			ms := -1
			if c, err := net.DialTimeout("tcp4", s.Addr, 3*time.Second); err == nil {
				ms = int(time.Since(t0).Milliseconds())
				c.Close()
			}
			mu.Lock()
			out[s.Name] = ms
			mu.Unlock()
		}()
	}
	wg.Wait()
	b, _ := json.Marshal(out)
	return string(b)
}

// ---- tunnel (runs inside the VPN extension / VpnService) ----

// Host is implemented by the app. Configure returns "" on success or an error text.
type Host interface {
	Configure(ip4, ip6 string, mtu int, dns string) string
	// TunFD returns the TUN descriptor after Configure (Android) or -1 (iOS).
	TunFD() int
	WritePacket(p []byte)
	Protect(fd int) bool
	Event(msg string)
}

type hostAdapter struct{ h Host }

func (a hostAdapter) Configure(ip4, ip6 string, mtu int, dns string) (int, error) {
	if e := a.h.Configure(ip4, ip6, mtu, dns); e != "" {
		return -1, errors.New(e)
	}
	return a.h.TunFD(), nil
}
func (a hostAdapter) WritePacket(p []byte) { a.h.WritePacket(p) }
func (a hostAdapter) Protect(fd int) bool  { return a.h.Protect(fd) }

type Tunnel struct {
	cl   *client.Client
	host Host
	done chan struct{}
	err  string
	mu   sync.Mutex
}

// NewTunnel prepares a tunnel from state JSON.
func NewTunnel(stateJSON string, host Host) (*Tunnel, error) {
	debug.SetMemoryLimit(28 << 20) // iOS extensions are limited to ~50 MB
	st, err := parse(stateJSON)
	if err != nil {
		return nil, err
	}
	var servers []client.ServerEntry
	for _, s := range st.cfg.Servers {
		sni := s.SNI
		if sni == "" {
			sni = s.Host
		}
		servers = append(servers, client.ServerEntry{Name: s.Name, Addr: s.Addr, SNI: sni})
	}
	cfg, err := client.NewConfig(st.DeviceID, st.Key, servers)
	if err != nil {
		return nil, err
	}
	cfg.Mode, cfg.Server = st.Mode, st.Server
	if cfg.Mode == "" {
		cfg.Mode = "smart"
	}
	cl := client.New(cfg)
	cl.AttachMobile(hostAdapter{host})
	return &Tunnel{cl: cl, host: host, done: make(chan struct{})}, nil
}

// Start runs the tunnel in the background.
func (t *Tunnel) Start() {
	go func() {
		for {
			select {
			case m := <-t.cl.Events:
				t.host.Event(m)
			case <-t.done:
				return
			}
		}
	}()
	go func() {
		err := t.cl.Run()
		if err != nil {
			t.mu.Lock()
			t.err = err.Error()
			t.mu.Unlock()
			t.host.Event("ОШИБКА: " + err.Error())
		}
		close(t.done)
	}()
}

func (t *Tunnel) Stop() {
	t.cl.Stop()
	select {
	case <-t.done:
	case <-time.After(5 * time.Second):
	}
}

// InputPacket passes one packet read from the OS (iOS packetFlow).
func (t *Tunnel) InputPacket(p []byte) { t.cl.InputPacket(append([]byte(nil), p...)) }

// Status returns the client status as JSON.
func (t *Tunnel) Status() string {
	st := t.cl.Status()
	t.mu.Lock()
	if t.err != "" {
		st.Error, st.State = t.err, "error"
	}
	t.mu.Unlock()
	b, _ := json.Marshal(st)
	return string(b)
}
