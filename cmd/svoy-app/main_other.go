//go:build !windows

package main

import (
	"flag"
	"fmt"
	"log"
	"net"
)

const platformName = "linux"

func protectDir(string) {}

// Development mode on Linux: run the engine and print the UI address.
func main() {
	dir := flag.String("dir", "/tmp/svoy-app", "data dir")
	flag.Parse()
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", uiPort))
	if err != nil {
		log.Fatal(err)
	}
	serveEngine(*dir, ln)
}

func platformExtras(*engine) {}
