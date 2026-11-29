package server

import (
	"bufio"
	"encoding/json"
	"net"
	"net/http"
	"net/mail"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Sign-ups from the cover website are stored locally on this server.
// The admin panel pulls them over the private status endpoint, so the
// public sites never talk to the admin domain.

type Signup struct {
	Time  string `json:"time"`
	Site  string `json:"site"`
	Name  string `json:"name"`
	Email string `json:"email"`
	IP    string `json:"ip"`
}

var (
	signupMu   sync.Mutex
	signupRate = map[string][]time.Time{}
)

func clean(s string, max int) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, s))
	for utf8.RuneCountInString(s) > max {
		_, n := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-n]
	}
	return s
}

func (s *Server) signupPost(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		w.Write([]byte(`{"ok":false}`))
		return
	}
	var in struct{ Name, Email string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"ok":false,"error":"bad request"}`))
		return
	}
	name, email := clean(in.Name, 80), strings.ToLower(clean(in.Email, 120))
	if a, err := mail.ParseAddress(email); err != nil || a.Address != email || !strings.Contains(email[strings.LastIndex(email, "@"):], ".") {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"ok":false,"error":"email"}`))
		return
	}
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	signupMu.Lock()
	now := time.Now()
	var recent []time.Time
	for _, t := range signupRate[ip] {
		if now.Sub(t) < time.Hour {
			recent = append(recent, t)
		}
	}
	if len(recent) >= 5 {
		signupMu.Unlock()
		w.WriteHeader(http.StatusTooManyRequests)
		w.Write([]byte(`{"ok":false,"error":"rate"}`))
		return
	}
	signupRate[ip] = append(recent, now)
	rec := Signup{Time: now.UTC().Format(time.RFC3339), Site: s.cfg.SiteName, Name: name, Email: email, IP: ip}
	os.MkdirAll(filepath.Dir(s.cfg.SignupFile), 0750)
	f, err := os.OpenFile(s.cfg.SignupFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0640)
	if err == nil {
		b, _ := json.Marshal(rec)
		f.Write(append(b, '\n'))
		f.Close()
	}
	signupMu.Unlock()
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(`{"ok":false}`))
		return
	}
	w.Write([]byte(`{"ok":true}`))
}

// signupsHandler lists stored sign-ups (private status listener only).
func (s *Server) signupsHandler(w http.ResponseWriter, r *http.Request) {
	signupMu.Lock()
	defer signupMu.Unlock()
	out := []Signup{}
	if f, err := os.Open(s.cfg.SignupFile); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			var x Signup
			if json.Unmarshal(sc.Bytes(), &x) == nil {
				out = append(out, x)
			}
		}
		f.Close()
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}
