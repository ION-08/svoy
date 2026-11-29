// svoy-app: desktop app (Windows first). One binary, two roles:
//   * launcher (normal user): starts the engine if needed, opens the window;
//   * engine (administrator): runs the tunnel and serves the UI on 127.0.0.1.
package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"svoy/internal/client"
)

// Set at build time with -ldflags "-X main.pubKeyB64=... -X main.version=...".
var (
	pubKeyB64 = ""
	version   = "dev"
	adminHost = "sync.codix.info"
	adminIP   = "212.43.150.98:443"
	// Bootstrap relays (VPN servers forwarding /api/v1/* to the admin): host@ip:port
	bootstrap = "cybergamehub.sbs@95.59.26.93:443,arcadeblocks.online@95.59.26.92:443"
)

const uiPort = 47123

//go:embed ui
var uiFS embed.FS

// ---- signed config ------------------------------------------------------------

type srvCfg struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Host string `json:"host"`
	Addr string `json:"addr"`
	SNI  string `json:"sni"`
	// optional, for the map
	Country string  `json:"country,omitempty"`
	City    string  `json:"city,omitempty"`
	Lat     float64 `json:"lat,omitempty"`
	Lon     float64 `json:"lon,omitempty"`
}

type srvInfo struct {
	Name    string  `json:"name"`
	IP      string  `json:"ip"`
	Country string  `json:"country"`
	City    string  `json:"city,omitempty"`
	Lat     float64 `json:"lat,omitempty"`
	Lon     float64 `json:"lon,omitempty"`
}

type appCfg struct {
	Version int      `json:"version"`
	Servers []srvCfg `json:"servers"`
	Issued  int64    `json:"issued"`
}

type state struct {
	DeviceID    uint32          `json:"device_id"`
	Key         string          `json:"key"`
	DeviceName  string          `json:"device_name"`
	Config      []byte          `json:"config"` // exact signed bytes (base64 in the file)
	Sig         string          `json:"sig"`
	Mode        string          `json:"mode"`
	Server      string          `json:"server"`
	AutoConnect bool            `json:"autoconnect"`
	LastRefresh int64           `json:"last_refresh"`

	cfg appCfg
}

func verifyConfig(raw []byte, sig string) (appCfg, error) {
	var c appCfg
	pk, err := base64.StdEncoding.DecodeString(pubKeyB64)
	if err != nil || len(pk) != ed25519.PublicKeySize {
		return c, errors.New("в программе нет ключа проверки (неправильная сборка)")
	}
	s, err := base64.StdEncoding.DecodeString(sig)
	if err != nil || !ed25519.Verify(pk, raw, s) {
		return c, errors.New("подпись списка серверов неверна")
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return c, fmt.Errorf("список серверов повреждён: %v", err)
	}
	if len(c.Servers) == 0 {
		return c, errors.New("в списке нет серверов")
	}
	return c, nil
}

// ---- talking to the admin -----------------------------------------------------

type endpoint struct {
	host string // TLS name and Host header
	addr string // ip:port to dial ("" = resolve host)
	tag  string
}

// boundControl is set by the platform: pins admin requests to the physical
// network so they work even while the kill switch blocks everything else.
var boundControl func(network, address string, rc syscall.RawConn) error

func (e *engine) endpoints() []endpoint {
	var eps []endpoint
	seen := map[string]bool{}
	add := func(ep endpoint) {
		k := ep.host + "|" + ep.addr
		if !seen[k] {
			seen[k] = true
			eps = append(eps, ep)
		}
	}
	e.mu.Lock()
	if e.st != nil {
		for _, s := range e.st.cfg.Servers {
			h := s.SNI
			if h == "" {
				h = s.Host
			}
			add(endpoint{h, s.Addr, "relay " + s.Name})
		}
	}
	e.mu.Unlock()
	for _, b := range strings.Split(bootstrap, ",") {
		if h, a, ok := strings.Cut(strings.TrimSpace(b), "@"); ok {
			add(endpoint{h, a, "relay " + h})
		}
	}
	add(endpoint{adminHost, adminIP, "admin direct"})
	add(endpoint{adminHost, "", "admin cdn"})
	return eps
}

// extraRoots is only for tests.
var extraRoots *x509.CertPool

func httpFor(ep endpoint) *http.Client {
	d := &net.Dialer{Timeout: 5 * time.Second, Control: boundControl}
	tr := &http.Transport{
		TLSClientConfig:     &tls.Config{ServerName: ep.host, MinVersion: tls.VersionTLS12, RootCAs: extraRoots},
		TLSHandshakeTimeout: 6 * time.Second,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if ep.addr != "" {
				addr = ep.addr
			}
			return d.DialContext(ctx, "tcp4", addr)
		},
	}
	return &http.Client{Transport: tr, Timeout: 15 * time.Second}
}

type apiError struct{ msg string }

func (a apiError) Error() string { return a.msg }

// call tries every endpoint until one answers. A JSON {"error"} answer from
// the admin is final (no point asking another path).
func (e *engine) call(path string, req any, resp any) error {
	body, _ := json.Marshal(req)
	var errs []string
	for _, ep := range e.endpoints() {
		r, err := http.NewRequest("POST", "https://"+ep.host+path, bytes.NewReader(body))
		if err != nil {
			continue
		}
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("User-Agent", "Svoy/"+version)
		res, err := httpFor(ep).Do(r)
		if err != nil {
			errs = append(errs, ep.tag+": "+shortErr(err))
			continue
		}
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		res.Body.Close()
		var ae struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(b, &ae) == nil && ae.Error != "" {
			return apiError{ae.Error}
		}
		if res.StatusCode != 200 {
			errs = append(errs, fmt.Sprintf("%s: HTTP %d", ep.tag, res.StatusCode))
			continue
		}
		if err := json.Unmarshal(b, resp); err != nil {
			errs = append(errs, ep.tag+": неверный ответ")
			continue
		}
		log.Printf("admin %s via %s ok", path, ep.tag)
		return nil
	}
	return fmt.Errorf("нет связи с сервером управления (%s)", strings.Join(errs, "; "))
}

func shortErr(err error) string {
	s := err.Error()
	if i := strings.LastIndex(s, ": "); i > 0 && len(s) > 80 {
		s = s[i+2:]
	}
	return s
}

type cfgResp struct {
	DeviceID uint32          `json:"device_id"`
	Key      string          `json:"key"`
	Config   json.RawMessage `json:"config"`
	Sig      string          `json:"sig"`
}

func (e *engine) activate(code string) error {
	code = strings.TrimSpace(code)
	if code == "" {
		return errors.New("введите код")
	}
	name, _ := os.Hostname()
	var r cfgResp
	if err := e.call("/api/v1/activate", map[string]any{"code": code, "platform": platformName, "device_name": name}, &r); err != nil {
		return err
	}
	c, err := verifyConfig(r.Config, r.Sig)
	if err != nil {
		return err
	}
	if k, err := hex.DecodeString(r.Key); err != nil || len(k) != 32 || r.DeviceID == 0 {
		return errors.New("сервер вернул неверные данные устройства")
	}
	st := &state{DeviceID: r.DeviceID, Key: r.Key, DeviceName: name, Config: r.Config, Sig: r.Sig,
		Mode: "smart", AutoConnect: true, LastRefresh: time.Now().Unix(), cfg: c}
	e.mu.Lock()
	e.st = st
	e.mu.Unlock()
	return e.save()
}

func (e *engine) mac(st *state, ts int64) string {
	k, _ := hex.DecodeString(st.Key)
	m := hmac.New(sha256.New, k)
	fmt.Fprintf(m, "cfg|%d|%d", st.DeviceID, ts)
	return hex.EncodeToString(m.Sum(nil))
}

// refresh downloads a newer signed server list. Returns true if it changed.
func (e *engine) refresh() (bool, error) {
	e.mu.Lock()
	st := e.st
	e.mu.Unlock()
	if st == nil {
		return false, errors.New("не активировано")
	}
	ts := time.Now().Unix()
	var r cfgResp
	if err := e.call("/api/v1/config", map[string]any{"device_id": st.DeviceID, "ts": ts, "mac": e.mac(st, ts)}, &r); err != nil {
		return false, err
	}
	c, err := verifyConfig(r.Config, r.Sig)
	if err != nil {
		return false, err
	}
	e.mu.Lock()
	changed := false
	if c.Version >= st.cfg.Version {
		changed = !bytes.Equal(r.Config, st.Config)
		st.Config, st.Sig, st.cfg = r.Config, r.Sig, c
	}
	st.LastRefresh = time.Now().Unix()
	e.mu.Unlock()
	return changed, e.save()
}

// ---- engine -------------------------------------------------------------------

type engine struct {
	mu      sync.Mutex
	dir     string
	st      *state
	cl      *client.Client
	done    chan struct{}
	runErr  string
	events  []string
	token   string
	pings   map[string]int
	errSince time.Time
}

func (e *engine) statePath() string { return filepath.Join(e.dir, "state", "state.json") }

func (e *engine) load() {
	b, err := os.ReadFile(e.statePath())
	if err != nil {
		return
	}
	var st state
	if json.Unmarshal(b, &st) != nil {
		return
	}
	c, err := verifyConfig(st.Config, st.Sig)
	if err != nil {
		log.Printf("stored config rejected: %v", err)
		return
	}
	st.cfg = c
	e.st = &st
}

func (e *engine) save() error {
	e.mu.Lock()
	st := e.st
	var b []byte
	if st != nil {
		b, _ = json.MarshalIndent(st, "", "  ")
	}
	e.mu.Unlock()
	p := e.statePath()
	if st == nil {
		os.Remove(p)
		return nil
	}
	os.MkdirAll(filepath.Dir(p), 0700)
	protectDir(filepath.Dir(p))
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func (e *engine) addEvent(s string) {
	e.mu.Lock()
	e.events = append(e.events, time.Now().Format("15:04:05")+"  "+s)
	if len(e.events) > 200 {
		e.events = e.events[len(e.events)-200:]
	}
	e.mu.Unlock()
}

func (e *engine) connect() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.st == nil {
		return errors.New("сначала введите код активации")
	}
	if e.cl != nil {
		return nil
	}
	var servers []client.ServerEntry
	for _, s := range e.st.cfg.Servers {
		sni := s.SNI
		if sni == "" {
			sni = s.Host
		}
		servers = append(servers, client.ServerEntry{Name: s.Name, Addr: s.Addr, SNI: sni})
	}
	cfg, err := client.NewConfig(e.st.DeviceID, e.st.Key, servers)
	if err != nil {
		return err
	}
	cfg.Mode, cfg.Server, cfg.TunName = e.st.Mode, e.st.Server, "Svoy"
	if cfg.Mode == "" {
		cfg.Mode = "smart"
	}
	cl := client.New(cfg)
	done := make(chan struct{})
	e.cl, e.done, e.runErr = cl, done, ""
	go func() {
		for {
			select {
			case m := <-cl.Events:
				e.addEvent(m)
			case <-done:
				return
			}
		}
	}()
	go func() {
		err := cl.Run()
		e.mu.Lock()
		if err != nil {
			e.runErr = err.Error()
			e.events = append(e.events, time.Now().Format("15:04:05")+"  ОШИБКА: "+err.Error())
		}
		if e.cl == cl {
			e.cl = nil
		}
		e.mu.Unlock()
		close(done)
	}()
	return nil
}

func (e *engine) disconnect() {
	e.mu.Lock()
	cl, done := e.cl, e.done
	e.mu.Unlock()
	if cl == nil {
		return
	}
	cl.Stop()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
	}
	e.mu.Lock()
	if e.cl == cl {
		e.cl = nil
	}
	e.mu.Unlock()
}

func (e *engine) restartIfRunning() {
	e.mu.Lock()
	running := e.cl != nil
	e.mu.Unlock()
	if running {
		e.disconnect()
		e.connect()
	}
}

// background: periodic config refresh; refresh sooner if nothing works.
func (e *engine) background() {
	// fresh server list right after start
	if changed, err := e.refresh(); err == nil && changed {
		e.addEvent("получен новый список серверов")
		e.restartIfRunning()
	}
	last := time.Now()
	for {
		time.Sleep(10 * time.Second)
		e.mu.Lock()
		st := e.st
		var status client.Status
		if e.cl != nil {
			status = e.cl.Status()
		}
		if status.State == "error" {
			if e.errSince.IsZero() {
				e.errSince = time.Now()
			}
		} else {
			e.errSince = time.Time{}
		}
		failing := !e.errSince.IsZero() && time.Since(e.errSince) > 45*time.Second
		e.mu.Unlock()
		if st == nil {
			continue
		}
		due := time.Since(time.Unix(st.LastRefresh, 0)) > 30*time.Minute
		if (due || failing) && time.Since(last) > 3*time.Minute {
			last = time.Now()
			changed, err := e.refresh()
			if err != nil {
				e.addEvent("обновление списка серверов: " + err.Error())
				continue
			}
			if changed {
				e.addEvent("получен новый список серверов")
				e.restartIfRunning()
			}
		}
	}
}

func (e *engine) pingServers() map[string]int {
	e.mu.Lock()
	var ss []srvCfg
	if e.st != nil {
		ss = e.st.cfg.Servers
	}
	e.mu.Unlock()
	out := map[string]int{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, s := range ss {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d := net.Dialer{Timeout: 3 * time.Second, Control: boundControl}
			t0 := time.Now()
			ms := -1
			if c, err := d.Dial("tcp4", s.Addr); err == nil {
				ms = int(time.Since(t0).Milliseconds())
				c.Close()
			}
			mu.Lock()
			out[s.Name] = ms
			mu.Unlock()
		}()
	}
	wg.Wait()
	e.mu.Lock()
	e.pings = out
	e.mu.Unlock()
	return out
}

// ---- local HTTP API for the window --------------------------------------------

type uiState struct {
	Activated   bool           `json:"activated"`
	Version     string         `json:"version"`
	DeviceName  string         `json:"device_name,omitempty"`
	DeviceID    uint32         `json:"device_id,omitempty"`
	Servers     []srvInfo      `json:"servers"`
	Pings       map[string]int `json:"pings,omitempty"`
	Mode        string         `json:"mode"`
	Server      string         `json:"server"`
	AutoConnect bool           `json:"autoconnect"`
	CfgVersion  int            `json:"config_version"`
	LastRefresh int64          `json:"last_refresh"`
	Running     bool           `json:"running"`
	RunError    string         `json:"run_error,omitempty"`
	Status      client.Status  `json:"status"`
	Events      []string       `json:"events,omitempty"`
}

func (e *engine) snapshot(withEvents bool) uiState {
	e.mu.Lock()
	defer e.mu.Unlock()
	u := uiState{Version: version, Servers: []srvInfo{}, Pings: e.pings, RunError: e.runErr}
	if e.st != nil {
		u.Activated, u.DeviceName, u.DeviceID = true, e.st.DeviceName, e.st.DeviceID
		u.Mode, u.Server, u.AutoConnect = e.st.Mode, e.st.Server, e.st.AutoConnect
		u.CfgVersion, u.LastRefresh = e.st.cfg.Version, e.st.LastRefresh
		for _, s := range e.st.cfg.Servers {
			ip, _, _ := net.SplitHostPort(s.Addr)
			u.Servers = append(u.Servers, srvInfo{s.Name, ip, strings.ToUpper(s.Country), s.City, s.Lat, s.Lon})
		}
	}
	if e.cl != nil {
		u.Running = true
		u.Status = e.cl.Status()
	} else {
		u.Status.State = "stopped"
	}
	if withEvents {
		n := len(e.events)
		u.Events = append([]string(nil), e.events[max(0, n-80):]...)
	}
	return u
}

func (e *engine) handler() http.Handler {
	mux := http.NewServeMux()
	sub, _ := fs.Sub(uiFS, "ui")
	static := http.FileServer(http.FS(sub))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		static.ServeHTTP(w, r)
	})
	mux.HandleFunc("/api/ping", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "svoy") })
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, version) })
	api := func(path string, f func(r *http.Request) (any, error)) {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Svoy-Token") != e.token || r.Method != "POST" {
				http.Error(w, "forbidden", 403)
				return
			}
			res, err := f(r)
			w.Header().Set("Content-Type", "application/json")
			if err != nil {
				w.WriteHeader(400)
				json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
				return
			}
			json.NewEncoder(w).Encode(res)
		})
	}
	body := func(r *http.Request, v any) error {
		return json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(v)
	}
	api("/api/state", func(r *http.Request) (any, error) { return e.snapshot(r.URL.Query().Has("events")), nil })
	api("/api/opened", func(r *http.Request) (any, error) {
		// window opened: refresh the server list in the background
		go func() {
			if changed, err := e.refresh(); err == nil && changed {
				e.addEvent("получен новый список серверов")
				e.restartIfRunning()
			}
		}()
		return map[string]bool{"ok": true}, nil
	})
	api("/api/activate", func(r *http.Request) (any, error) {
		var q struct{ Code string }
		body(r, &q)
		if err := e.activate(q.Code); err != nil {
			return nil, err
		}
		go e.pingServers()
		return e.snapshot(false), e.connect()
	})
	api("/api/connect", func(r *http.Request) (any, error) {
		err := e.connect()
		e.setAuto(true)
		return e.snapshot(false), err
	})
	api("/api/disconnect", func(r *http.Request) (any, error) {
		e.disconnect()
		e.setAuto(false)
		return e.snapshot(false), nil
	})
	api("/api/settings", func(r *http.Request) (any, error) {
		var q struct {
			Mode   *string `json:"mode"`
			Server *string `json:"server"`
		}
		body(r, &q)
		e.mu.Lock()
		if e.st == nil {
			e.mu.Unlock()
			return nil, errors.New("не активировано")
		}
		if q.Mode != nil && (*q.Mode == "auto" || *q.Mode == "smart" || *q.Mode == "manual") {
			e.st.Mode = *q.Mode
		}
		if q.Server != nil {
			e.st.Server = *q.Server
		}
		e.mu.Unlock()
		e.save()
		go e.restartIfRunning()
		return e.snapshot(false), nil
	})
	api("/api/pings", func(r *http.Request) (any, error) { return e.pingServers(), nil })
	api("/api/refresh", func(r *http.Request) (any, error) {
		changed, err := e.refresh()
		if err != nil {
			return nil, err
		}
		if changed {
			go e.restartIfRunning()
		}
		return e.snapshot(false), nil
	})
	api("/api/logout", func(r *http.Request) (any, error) {
		e.disconnect()
		e.mu.Lock()
		e.st = nil
		e.mu.Unlock()
		e.save()
		return e.snapshot(false), nil
	})
	api("/api/quit", func(r *http.Request) (any, error) {
		go func() { time.Sleep(300 * time.Millisecond); e.disconnect(); os.Exit(0) }()
		return map[string]bool{"ok": true}, nil
	})
	return mux
}

func (e *engine) setAuto(on bool) {
	e.mu.Lock()
	if e.st != nil {
		e.st.AutoConnect = on
	}
	e.mu.Unlock()
	e.save()
}

func newToken() string {
	b := make([]byte, 18)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// serveEngine runs until the process exits. ln is already bound (single instance).
func serveEngine(dir string, ln net.Listener) {
	e := &engine{dir: dir, token: newToken()}
	os.MkdirAll(dir, 0755)
	if err := os.WriteFile(filepath.Join(dir, "ui.token"), []byte(e.token), 0644); err != nil {
		log.Printf("token: %v", err)
	}
	e.load()
	if e.st != nil && e.st.AutoConnect {
		e.connect()
	}
	go e.background()
	go e.pingServers()
	srv := &http.Server{Handler: e.handler(), ReadHeaderTimeout: 5 * time.Second}
	log.Printf("engine %s on %s", version, ln.Addr())
	log.Fatal(srv.Serve(ln))
}

// sortedKeys is a helper for stable output.
func sortedKeys(m map[string]int) []string {
	k := make([]string, 0, len(m))
	for x := range m {
		k = append(k, x)
	}
	sort.Strings(k)
	return k
}
