#!/usr/bin/env bash
# Real-network test of a Svoy server FROM another machine (e.g. server A tests server B).
# Runs the client in an isolated network namespace, so this machine's own traffic is untouched.
#
#   On server B:  svoy-ctl add --name selftest   (copy the printed --id/--key), restart svoy-server
#   On server A:  sudo ./deploy/selftest.sh <B-ip> <B-domain> <id> <key>
set -euo pipefail
IP="${1:?usage: $0 <server-ip> <domain> <id> <key>}"; DOMAIN="${2:?}"; ID="${3:?}"; KEY="${4:?}"
NS=svoytest; T=/tmp/svoy-selftest; mkdir -p "$T"
OUT=$(ip route get 1.1.1.1 | awk '{for(i=1;i<NF;i++) if($i=="dev") print $(i+1)}')
cleanup() { pkill -f "svoy-client -config $T/client.json" 2>/dev/null || true; ip netns del $NS 2>/dev/null || true
  iptables -t nat -D POSTROUTING -s 10.200.0.0/30 -o "$OUT" -j MASQUERADE 2>/dev/null || true; ip link del svt0 2>/dev/null || true; }
trap cleanup EXIT; cleanup

ip netns add $NS; ip link add svt0 type veth peer name svt1; ip link set svt1 netns $NS
ip addr add 10.200.0.1/30 dev svt0; ip link set svt0 up
ip netns exec $NS sh -c 'ip addr add 10.200.0.2/30 dev svt1; ip link set svt1 up; ip link set lo up; ip route add default via 10.200.0.1'
sysctl -qw net.ipv4.ip_forward=1; iptables -t nat -A POSTROUTING -s 10.200.0.0/30 -o "$OUT" -j MASQUERADE
mkdir -p /etc/netns/$NS; echo "nameserver 1.1.1.1" > /etc/netns/$NS/resolv.conf
cat > "$T/client.json" <<J
{"client_id": $ID, "key": "$KEY", "mode": "manual", "server": "test",
 "servers": [{"name": "test", "addr": "$IP:443", "sni": "$DOMAIN"}],
 "status_file": "$T/status.json", "kill_switch": true}
J
echo "direct exit IP:  $(ip netns exec $NS curl -s --max-time 8 https://api.ipify.org || echo none)"
ip netns exec $NS svoy-client -config "$T/client.json" > "$T/client.log" 2>&1 &
for i in $(seq 1 40); do grep -q '"connected"' "$T/status.json" 2>/dev/null && break; sleep 0.5; done
grep -q '"connected"' "$T/status.json" || { echo "FAIL: not connected"; cat "$T/client.log"; exit 1; }
grep -a CONNECTED "$T/client.log"
echo "tunnel exit IP:  $(ip netns exec $NS curl -s --max-time 10 https://api.ipify.org)   (must be $IP)"
echo "DNS via tunnel:  $(ip netns exec $NS getent hosts example.com | awk '{print $1}')"
ip netns exec $NS curl -s --max-time 60 -o /dev/null -w "download 100 MB: %{speed_download} B/s\n" https://nbg1-speed.hetzner.com/100MB.bin || echo "download test failed"
ip netns exec $NS curl -s -6 --max-time 8 https://api64.ipify.org >/dev/null 2>&1 && echo "IPv6 via tunnel: OK" || echo "IPv6 via tunnel: not available"
echo "PASS"
