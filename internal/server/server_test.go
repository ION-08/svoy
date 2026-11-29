package server

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSafeFS(t *testing.T) {
	d := t.TempDir()
	os.WriteFile(filepath.Join(d, "index.html"), []byte("home"), 0644)
	os.MkdirAll(filepath.Join(d, "img"), 0755)
	os.WriteFile(filepath.Join(d, "img", "a.jpg"), []byte("x"), 0644)
	os.WriteFile(filepath.Join(d, ".env"), []byte("secret"), 0644)
	os.MkdirAll(filepath.Join(d, ".well-known", "acme-challenge"), 0755)
	os.WriteFile(filepath.Join(d, ".well-known", "acme-challenge", "tok"), []byte("acme"), 0644)
	s := &Server{cfg: &Config{DecoyDir: d, SignupFile: filepath.Join(d, "s.jsonl"), SiteName: "t"}}
	h := s.decoyHandler()
	cases := map[string]int{"/": 200, "/img/": 404, "/img/a.jpg": 200, "/.env": 404, "/.well-known/acme-challenge/tok": 200}
	for p, want := range cases {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest("GET", p, nil))
		if rr.Code != want {
			t.Errorf("%s: got %d want %d", p, rr.Code, want)
		}
		if p == "/.env" && strings.Contains(rr.Body.String(), "secret") {
			t.Error("dotfile leaked")
		}
	}
}

func TestSignup(t *testing.T) {
	d := t.TempDir()
	s := &Server{cfg: &Config{DecoyDir: d, SignupFile: filepath.Join(d, "s.jsonl"), SiteName: "Игры"}}
	h := s.decoyHandler()
	post := func(body string, ip string) int {
		r := httptest.NewRequest("POST", "/api/signup", bytes.NewBufferString(body))
		r.RemoteAddr = ip + ":1234"
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, r)
		return rr.Code
	}
	if c := post(`{"name":"Аня","email":"Anya@Example.com"}`, "1.1.1.1"); c != 200 {
		t.Fatal("valid signup", c)
	}
	for _, bad := range []string{`{"name":"x","email":"nope"}`, `{"name":"x","email":"a@b"}`, `{"email":"Bob <b@c.d>"}`, `garbage`} {
		if c := post(bad, "2.2.2.2"); c != 400 {
			t.Errorf("bad %s accepted: %d", bad, c)
		}
	}
	for i := 0; i < 5; i++ {
		post(`{"name":"x","email":"x@y.zz"}`, "3.3.3.3")
	}
	if c := post(`{"name":"x","email":"x@y.zz"}`, "3.3.3.3"); c != http.StatusTooManyRequests {
		t.Error("rate limit not applied", c)
	}
	rr := httptest.NewRecorder()
	s.signupsHandler(rr, httptest.NewRequest("GET", "/signups", nil))
	if !strings.Contains(rr.Body.String(), "anya@example.com") || !strings.Contains(rr.Body.String(), "Игры") {
		t.Fatal(rr.Body.String())
	}
}
