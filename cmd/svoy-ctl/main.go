// svoy-ctl manages devices on a Svoy server.
//
//	svoy-ctl add --name ivan-iphone                 new device (key generated)
//	svoy-ctl add --name x --id 3 --host 12 --key K  same device on another server
//	svoy-ctl list | remove --id 3 | signups
//	svoy-ctl client-config --id 3 --server de=203.0.113.10:443@photo.site --server nl=...
package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
)

var cfgPath = "/etc/svoy/server.json"

type client struct {
	ID   uint32 `json:"id"`
	Name string `json:"name"`
	Key  string `json:"key"`
	Host int    `json:"host"`
}

func load() (map[string]json.RawMessage, []client) {
	b, err := os.ReadFile(cfgPath)
	die(err)
	var m map[string]json.RawMessage
	die(json.Unmarshal(b, &m))
	var cs []client
	if raw, ok := m["clients"]; ok {
		die(json.Unmarshal(raw, &cs))
	}
	return m, cs
}

func save(m map[string]json.RawMessage, cs []client) {
	sort.Slice(cs, func(i, j int) bool { return cs[i].ID < cs[j].ID })
	raw, _ := json.Marshal(cs)
	m["clients"] = raw
	out, _ := json.MarshalIndent(m, "", "  ")
	tmp := cfgPath + ".tmp"
	die(os.WriteFile(tmp, append(out, '\n'), 0600))
	die(os.Rename(tmp, cfgPath))
}

func die(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

func main() {
	if len(os.Args) < 2 {
		fmt.Println("usage: svoy-ctl add|list|remove|signups|client-config [flags]  (svoy-ctl <cmd> -h)")
		os.Exit(2)
	}
	cmd := os.Args[1]
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	fs.StringVar(&cfgPath, "config", cfgPath, "server config")
	name := fs.String("name", "", "device name")
	id := fs.Uint("id", 0, "device id (auto if 0)")
	host := fs.Int("host", 0, "tunnel host number 2..250 (auto if 0)")
	key := fs.String("key", "", "64-hex key (generated if empty)")
	var servers multi
	fs.Var(&servers, "server", "name=IP:443@domain (repeat)")
	fs.Parse(os.Args[2:])

	switch cmd {
	case "add":
		if *name == "" {
			die(fmt.Errorf("--name is required"))
		}
		m, cs := load()
		usedID, usedHost := map[uint32]bool{}, map[int]bool{}
		for _, c := range cs {
			usedID[c.ID], usedHost[c.Host] = true, true
		}
		c := client{ID: uint32(*id), Name: *name, Key: *key, Host: *host}
		if c.ID == 0 {
			for c.ID = 1; usedID[c.ID]; c.ID++ {
			}
		} else if usedID[c.ID] {
			die(fmt.Errorf("id %d already exists", c.ID))
		}
		if c.Host == 0 {
			for c.Host = 10; usedHost[c.Host]; c.Host++ {
			}
		} else if usedHost[c.Host] {
			die(fmt.Errorf("host %d already used", c.Host))
		}
		if c.Host < 2 || c.Host > 250 {
			die(fmt.Errorf("no free host numbers"))
		}
		if c.Key == "" {
			b := make([]byte, 32)
			rand.Read(b)
			c.Key = hex.EncodeToString(b)
		} else if b, err := hex.DecodeString(c.Key); err != nil || len(b) != 32 {
			die(fmt.Errorf("--key must be 64 hex characters"))
		}
		save(m, append(cs, c))
		fmt.Printf("added device %d %q (tunnel 10.77.0.%d)\n\n", c.ID, c.Name, c.Host)
		fmt.Printf("Run the SAME command on every other server:\n  svoy-ctl add --id %d --host %d --name %q --key %s\n\n", c.ID, c.Host, c.Name, c.Key)
		fmt.Println("Then on each server: systemctl restart svoy-server")
	case "list":
		_, cs := load()
		for _, c := range cs {
			fmt.Printf("%4d  host %-3d  %s\n", c.ID, c.Host, c.Name)
		}
	case "remove":
		m, cs := load()
		out := cs[:0]
		found := false
		for _, c := range cs {
			if c.ID == uint32(*id) {
				found = true
				continue
			}
			out = append(out, c)
		}
		if !found {
			die(fmt.Errorf("no device with id %d", *id))
		}
		save(m, out)
		fmt.Println("removed; run on every server, then: systemctl restart svoy-server")
	case "signups":
		hc := http.Client{Timeout: 5 * time.Second}
		r, err := hc.Get("http://127.0.0.1:7070/signups")
		die(err)
		io.Copy(os.Stdout, r.Body)
	case "client-config":
		_, cs := load()
		var c *client
		for i := range cs {
			if cs[i].ID == uint32(*id) {
				c = &cs[i]
			}
		}
		if c == nil {
			die(fmt.Errorf("no device with id %d", *id))
		}
		if len(servers) == 0 {
			die(fmt.Errorf("give at least one --server name=IP:443@domain"))
		}
		type se struct {
			Name string `json:"name"`
			Addr string `json:"addr"`
			SNI  string `json:"sni"`
		}
		var list []se
		for _, s := range servers {
			n, rest, ok1 := strings.Cut(s, "=")
			addr, sni, ok2 := strings.Cut(rest, "@")
			if !ok1 || !ok2 {
				die(fmt.Errorf("bad --server %q, want name=IP:443@domain", s))
			}
			list = append(list, se{n, addr, sni})
		}
		out, _ := json.MarshalIndent(map[string]any{"client_id": c.ID, "key": c.Key, "mode": "smart", "servers": list,
			"kill_switch": true, "adaptive": true}, "", "  ")
		fmt.Println(string(out))
	default:
		die(fmt.Errorf("unknown command %q", cmd))
	}
}
