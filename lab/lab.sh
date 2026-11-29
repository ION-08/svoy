#!/usr/bin/env bash
# Svoy lab: network namespaces that emulate a censored ISP.
#
#   cli ──── isp (censor router) ──┬── srv1  (provider A, 10.0.2.2)
#                                  ├── srv2  (provider B, 10.0.3.2)
#                                  └── inet  (web + DNS, 10.0.4.2)
#
# Usage: lab.sh up | down | censor <scenario> | clear
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
BIN="$ROOT/bin"
LAB=/tmp/svoylab
NS="cli isp srv1 srv2 inet"
X() { ip netns exec "$@"; }
V6=0; [ -e /proc/net/if_inet6 ] && V6=1

link() { # link <nsA> <ifA> <addrA4> <addrA6> <nsB> <ifB> <addrB4> <addrB6>
  ip link add "tmpa$$" type veth peer name "tmpb$$"
  ip link set "tmpa$$" netns "$1"; X "$1" ip link set "tmpa$$" name "$2"
  ip link set "tmpb$$" netns "$5"; X "$5" ip link set "tmpb$$" name "$6"
  X "$1" ip addr add "$3" dev "$2"; [ $V6 = 1 ] && X "$1" ip -6 addr add "$4" dev "$2" nodad; X "$1" ip link set "$2" up
  X "$5" ip addr add "$7" dev "$6"; [ $V6 = 1 ] && X "$5" ip -6 addr add "$8" dev "$6" nodad; X "$5" ip link set "$6" up
}

up() {
  down 2>/dev/null || true
  mkdir -p "$LAB" /etc/netns/cli
  for n in $NS; do ip netns add "$n"; X "$n" ip link set lo up; done
  link cli eth0 10.0.1.2/24 fd00:1::2/64  isp c0 10.0.1.1/24 fd00:1::1/64
  link srv1 eth0 10.0.2.2/24 fd00:2::2/64 isp s1 10.0.2.1/24 fd00:2::1/64
  link srv2 eth0 10.0.3.2/24 fd00:3::2/64 isp s2 10.0.3.1/24 fd00:3::1/64
  link inet eth0 10.0.4.2/24 fd00:4::2/64 isp i0 10.0.4.1/24 fd00:4::1/64
  X isp sysctl -qw net.ipv4.ip_forward=1; [ $V6 = 1 ] && X isp sysctl -qw net.ipv6.conf.all.forwarding=1
  for n in cli:1 srv1:2 srv2:3 inet:4; do
    X "${n%%:*}" ip route add default via 10.0.${n##*:}.1
    [ $V6 = 1 ] && X "${n%%:*}" ip -6 route add default via fd00:${n##*:}::1 || true
  done
  echo "nameserver 10.0.4.2" > /etc/netns/cli/resolv.conf

  # TLS certificate for the cover domain, signed by a lab CA.
  if [ ! -f "$LAB/ca.pem" ]; then
    openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 30 -subj "/CN=Lab Root CA" \
      -keyout "$LAB/ca.key" -out "$LAB/ca.pem" 2>/dev/null
    for d in photo-lab.lab games-lab.lab; do
      openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -subj "/CN=$d" -keyout "$LAB/$d.key" -out "$LAB/$d.csr" 2>/dev/null
      printf "subjectAltName=DNS:%s\n" "$d" > "$LAB/$d.ext"
      openssl x509 -req -in "$LAB/$d.csr" -CA "$LAB/ca.pem" -CAkey "$LAB/ca.key" -CAcreateserial -days 30 \
        -extfile "$LAB/$d.ext" -out "$LAB/$d.pem" 2>/dev/null
    done
  fi
  # Internet: web + DNS, 100 MB test file.
  mkdir -p /tmp/labweb
  [ -f /tmp/labweb/100mb.bin ] || head -c 104857600 /dev/urandom > /tmp/labweb/100mb.bin
  echo "hello from the internet" > /tmp/labweb/index.html
  X inet "$BIN/labtools" -dir /tmp/labweb > "$LAB/inet.log" 2>&1 &
  echo $! > "$LAB/inet.pid"
  echo "lab up"
}

down() {
  for f in "$LAB"/*.pid; do [ -f "$f" ] && kill "$(cat "$f")" 2>/dev/null; rm -f "$f"; done
  for n in $NS; do ip netns del "$n" 2>/dev/null || true; done
  rm -rf /etc/netns/cli
}

# Censor scenarios applied on the ISP router (FORWARD chain).
clear_censor() { X isp iptables -F FORWARD; [ $V6 = 1 ] && X isp ip6tables -F FORWARD || true; }
censor() {
  clear_censor
  case "$1" in
    freeze16k)   # server->client stalls after 16 KB on any TLS connection to provider A; no FIN/RST
      X isp iptables -A FORWARD -s 10.0.2.2 -p tcp --sport 443 -m connbytes --connbytes 16384: --connbytes-dir reply --connbytes-mode bytes -j DROP ;;
    freeze16k-all)  # same on both providers
      for s in 10.0.2.2 10.0.3.2; do
        X isp iptables -A FORWARD -s $s -p tcp --sport 443 -m connbytes --connbytes 16384: --connbytes-dir reply --connbytes-mode bytes -j DROP
      done ;;
    up32k|up34k|up36k)  # client->server stalls after N KB
      n=$(( ${1//[!0-9]/} * 1024 ))
      for s in 10.0.2.2 10.0.3.2; do
        X isp iptables -A FORWARD -d $s -p tcp --dport 443 -m connbytes --connbytes $n: --connbytes-dir original --connbytes-mode bytes -j DROP
      done ;;
    blackhole1)  # primary server silently unreachable (existing and new connections)
      X isp iptables -A FORWARD -d 10.0.2.2 -j DROP; X isp iptables -A FORWARD -s 10.0.2.2 -j DROP ;;
    blackhole-all)
      for s in 10.0.2.2 10.0.3.2; do X isp iptables -A FORWARD -d $s -j DROP; X isp iptables -A FORWARD -s $s -j DROP; done ;;
    noudp)       # UDP blocked for the client
      X isp iptables -A FORWARD -i c0 -p udp -j DROP; [ $V6 = 1 ] && X isp ip6tables -A FORWARD -i c0 -p udp -j DROP || true ;;
    none) ;;
    *) echo "unknown scenario $1"; exit 1 ;;
  esac
  echo "censor: $1"
}

case "${1:-}" in
  up) up ;;
  down) down ;;
  censor) censor "$2" ;;
  clear) clear_censor ;;
  *) echo "usage: $0 up|down|censor <scenario>|clear"; exit 1 ;;
esac
