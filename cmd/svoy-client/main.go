package main

import (
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	"svoy/internal/client"
)

func main() {
	cfgPath := flag.String("config", "/etc/svoy/client.json", "config file")
	mode := flag.String("mode", "", "override mode: auto | smart | manual")
	srv := flag.String("server", "", "server name for manual mode")
	flag.Parse()
	cfg, err := client.LoadConfig(*cfgPath)
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	if *mode != "" {
		cfg.Mode = *mode
	}
	if *srv != "" {
		cfg.Server = *srv
	}
	c := client.New(cfg)
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	go func() { <-sig; c.Stop() }()
	if err := c.Run(); err != nil {
		log.Fatalf("client: %v", err)
	}
}
