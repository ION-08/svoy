package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Self-update for the desktop app: builds.json lists the current Svoy.exe with its SHA-256.

var updateManifests = []string{
	"https://raw.githubusercontent.com/ION-08/svoy/builds/builds.json",
}

type buildFile struct {
	File    string `json:"file"`
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
	URL     string `json:"url"`
}

// newerVersion compares dotted numeric versions ("2026.12.4.2100"). "dev" is never updated.
func newerVersion(remote, local string) bool {
	if local == "dev" || remote == "" {
		return false
	}
	r, l := strings.Split(remote, "."), strings.Split(local, ".")
	for i := 0; i < len(r) || i < len(l); i++ {
		var a, b int
		if i < len(r) {
			a, _ = strconv.Atoi(r[i])
		}
		if i < len(l) {
			b, _ = strconv.Atoi(l[i])
		}
		if a != b {
			return a > b
		}
	}
	return false
}

// fetchUpdate returns the verified new binary, or nil if the running version is current.
func fetchUpdate(platform string) (*buildFile, []byte, error) {
	hc := &http.Client{Timeout: 2 * time.Minute}
	var lastErr error
	for _, mu := range updateManifests {
		r, err := hc.Get(mu)
		if err != nil {
			lastErr = err
			continue
		}
		var m struct {
			Files map[string]buildFile `json:"files"`
		}
		err = json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&m)
		r.Body.Close()
		if err != nil {
			lastErr = err
			continue
		}
		f, ok := m.Files[platform]
		if !ok || !newerVersion(f.Version, version) {
			return nil, nil, nil
		}
		if len(f.SHA256) != 64 || f.URL == "" || !strings.HasPrefix(f.URL, "https://") {
			return nil, nil, errors.New("неверный манифест обновления")
		}
		r, err = hc.Get(f.URL)
		if err != nil {
			lastErr = err
			continue
		}
		b, err := io.ReadAll(io.LimitReader(r.Body, 64<<20))
		r.Body.Close()
		if err != nil || r.StatusCode != 200 {
			lastErr = fmt.Errorf("загрузка: HTTP %d %v", r.StatusCode, err)
			continue
		}
		sum := sha256.Sum256(b)
		if !strings.EqualFold(hex.EncodeToString(sum[:]), f.SHA256) {
			return nil, nil, errors.New("контрольная сумма обновления не совпала")
		}
		return &f, b, nil
	}
	return nil, nil, lastErr
}

// chooseServer: "" = fastest (keeps auto/smart mode), otherwise a fixed server.
func (e *engine) chooseServer(name string) {
	e.mu.Lock()
	if e.st == nil {
		e.mu.Unlock()
		return
	}
	if name == "" {
		if e.st.Mode == "manual" {
			e.st.Mode = "smart"
		}
	} else {
		e.st.Mode, e.st.Server = "manual", name
	}
	running := e.cl != nil
	e.mu.Unlock()
	e.save()
	if running {
		e.restartIfRunning()
	} else {
		e.connect()
		e.setAuto(true)
	}
}
