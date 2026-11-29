// labtools: tiny "internet" for the lab — DNS + HTTP file server.
package main

import (
	"encoding/binary"
	"flag"
	"io"
	"strconv"
	"log"
	"net"
	"net/http"
	"strings"
)

func main() {
	dir := flag.String("dir", "/tmp/labweb", "files to serve")
	a4 := flag.String("a", "10.0.4.2", "A record for *.lab")
	a6 := flag.String("aaaa", "fd00:4::2", "AAAA record for *.lab")
	flag.Parse()
	go dns(net.ParseIP(*a4).To4(), net.ParseIP(*a6).To16())
	http.Handle("/", http.FileServer(http.Dir(*dir)))
	http.HandleFunc("/upload", func(w http.ResponseWriter, r *http.Request) {
		n, _ := io.Copy(io.Discard, r.Body)
		w.Write([]byte(strconv.FormatInt(n, 10) + "\n"))
	})
	http.HandleFunc("/ip", func(w http.ResponseWriter, r *http.Request) {
		h, _, _ := net.SplitHostPort(r.RemoteAddr)
		w.Write([]byte(h + "\n"))
	})
	log.Fatal(http.ListenAndServe(":80", nil))
}

func dns(a4, a6 net.IP) {
	pc, err := net.ListenPacket("udp", ":53")
	if err != nil {
		log.Fatal(err)
	}
	buf := make([]byte, 1500)
	for {
		n, from, err := pc.ReadFrom(buf)
		if err != nil || n < 12 {
			continue
		}
		q := buf[:n]
		// parse first question name
		i := 12
		var labels []string
		for i < n && q[i] != 0 {
			l := int(q[i])
			labels = append(labels, string(q[i+1:i+1+l]))
			i += l + 1
		}
		i++
		if i+4 > n {
			continue
		}
		qtype := binary.BigEndian.Uint16(q[i:])
		qend := i + 4
		name := strings.Join(labels, ".")
		resp := append([]byte(nil), q[:qend]...)
		resp[2] = 0x81
		resp[3] = 0x80
		binary.BigEndian.PutUint16(resp[6:], 0)
		binary.BigEndian.PutUint16(resp[8:], 0)
		binary.BigEndian.PutUint16(resp[10:], 0)
		if strings.HasSuffix(name, ".lab") || name == "lab" {
			var rd []byte
			if qtype == 1 {
				rd = a4
			} else if qtype == 28 {
				rd = a6
			}
			if rd != nil {
				binary.BigEndian.PutUint16(resp[6:], 1)
				rr := []byte{0xc0, 12}
				rr = binary.BigEndian.AppendUint16(rr, qtype)
				rr = binary.BigEndian.AppendUint16(rr, 1)
				rr = binary.BigEndian.AppendUint32(rr, 60)
				rr = binary.BigEndian.AppendUint16(rr, uint16(len(rd)))
				rr = append(rr, rd...)
				resp = append(resp, rr...)
			}
		} else {
			resp[3] = 0x83 // NXDOMAIN
		}
		pc.WriteTo(resp, from)
	}
}
