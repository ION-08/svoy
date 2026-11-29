package client

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
)

type ServerEntry struct {
	Name   string `json:"name"`
	Addr   string `json:"addr"`    // "203.0.113.7:443"
	SNI    string `json:"sni"`     // the cover-site domain
	CAFile string `json:"ca_file"` // optional extra CA (lab only); empty = system roots
}

type Config struct {
	ClientID uint32        `json:"client_id"`
	Key      string        `json:"key"`
	Servers  []ServerEntry `json:"servers"`
	// Mode: "auto" (fastest at connect, fail over), "smart" (same + switch
	// when a server degrades), "manual" (only Server, never switch).
	Mode   string `json:"mode"`
	Server string `json:"server"`

	TunName        string `json:"tun_name"`
	SetDNS         bool   `json:"set_dns"`
	ResolvConf     string `json:"resolv_conf"` // file to write DNS to (default /etc/resolv.conf)
	KillSwitch     bool   `json:"kill_switch"`
	AllowLAN       bool   `json:"allow_lan"` // let local network (printers, router) bypass the kill switch
	FwMark         int    `json:"fwmark"`
	Carriers       int    `json:"carriers"`         // parallel connections per session
	MaxDown        int    `json:"max_down"`         // force per-connection download budget (bytes, 0 = adaptive)
	MaxUp          int    `json:"max_up"`           // force per-connection upload budget (bytes, 0 = adaptive)
	Adaptive       bool   `json:"adaptive"`         // learn freeze thresholds automatically
	StallMs        int    `json:"stall_timeout_ms"` // no progress for this long = dead connection
	PingMs         int    `json:"ping_interval_ms"`
	Attempts       int    `json:"attempts_per_server"`
	StatusFile     string `json:"status_file"`

	key []byte
}

func LoadConfig(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c := &Config{Mode: "smart", TunName: "svoy0", KillSwitch: true, FwMark: 0x5356, Carriers: 2,
		Adaptive: true, StallMs: 3000, PingMs: 1000, Attempts: 3, SetDNS: true,
		ResolvConf: "/etc/resolv.conf", StatusFile: "/run/svoy/status.json"}
	if err := json.Unmarshal(b, c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if c.key, err = hex.DecodeString(c.Key); err != nil || len(c.key) != 32 {
		return nil, fmt.Errorf("key must be 64 hex chars")
	}
	if len(c.Servers) == 0 {
		return nil, fmt.Errorf("no servers in config")
	}
	if c.Carriers < 1 {
		c.Carriers = 1
	}
	return c, nil
}

// NewConfig builds a config in memory (apps) with the standard defaults.
func NewConfig(id uint32, keyHex string, servers []ServerEntry) (*Config, error) {
	c := &Config{ClientID: id, Key: keyHex, Servers: servers, Mode: "smart", TunName: "svoy0", KillSwitch: true,
		FwMark: 0x5356, Carriers: 2, Adaptive: true, StallMs: 3000, PingMs: 1000, Attempts: 3, SetDNS: true,
		ResolvConf: "/etc/resolv.conf"}
	var err error
	if c.key, err = hex.DecodeString(keyHex); err != nil || len(c.key) != 32 {
		return nil, fmt.Errorf("key must be 64 hex chars")
	}
	if len(servers) == 0 {
		return nil, fmt.Errorf("no servers in config")
	}
	return c, nil
}
