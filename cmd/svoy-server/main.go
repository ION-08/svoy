package main

import (
	"flag"
	"log"

	"svoy/internal/server"
)

func main() {
	cfgPath := flag.String("config", "/etc/svoy/server.json", "config file")
	flag.Parse()
	cfg, err := server.LoadConfig(*cfgPath)
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	s, err := server.New(cfg)
	if err != nil {
		log.Fatalf("server: %v", err)
	}
	log.Fatal(s.Run())
}
