#!/usr/bin/env bash
# Svoy lab test suite. Requires: lab.sh up, run.sh servers.
ROOT="$(cd "$(dirname "$0")/.." && pwd)"; LAB=/tmp/svoylab
X() { ip netns exec "$@"; }
L() { bash "$ROOT/lab/lab.sh" "$@" >/dev/null; }
R() { bash "$ROOT/lab/run.sh" "$@"; }
now() { date +%s.%N; }
el() { awk "BEGIN{printf \"%.1f\", $2-$1}"; }
st() { python3 -c "import json;d=json.load(open('$LAB/status.json'));print(d.get('$1',''))" 2>/dev/null; }
ok() { echo "  PASS  $*"; }
bad() { echo "  FAIL  $*"; FAILS=$((FAILS+1)); }
FAILS=0

wait_connected() { # wait_connected <timeout_s>
  local t0=$(now); for _ in $(seq 1 $(( $1 * 5 ))); do
    [ "$(st state)" = connected ] && { el $t0 $(now); return 0; }; sleep 0.2; done; return 1; }
wait_traffic() { # time until an HTTP request through the tunnel succeeds
  local t0=$(now); for _ in $(seq 1 ${1:-150}); do
    X cli curl -s -m1 http://files.lab/ip >/dev/null 2>&1 && { el $t0 $(now); return 0; }; sleep 0.2; done; return 1; }
leakcap_start() { X cli timeout ${1:-30} tcpdump -U -ni eth0 -w $LAB/leak.pcap 'not arp and not (tcp port 443 and (host 10.0.2.2 or host 10.0.3.2))' >/dev/null 2>&1 & LEAKPID=$!; sleep 0.5; }
leakcap_stop() { kill $LEAKPID 2>/dev/null; wait $LEAKPID 2>/dev/null; tcpdump -nr $LAB/leak.pcap 2>/dev/null | wc -l; }
fresh_client() { R stop-client; L clear; rm -f $LAB/status.json; R client "$@"; }

echo "== 1. Healthy path"
fresh_client; t=$(wait_connected 15) && ok "connected (data verified both ways) in ${t}s" || bad "did not connect"
ip=$(X cli curl -s -m5 http://files.lab/ip); [ "$ip" = 10.0.2.2 ] && ok "exit IP $ip (server 1)" || bad "exit IP '$ip'"
d=$(X cli dig +short +time=2 +tries=1 files.lab); [ "$d" = 10.0.4.2 ] && ok "DNS through tunnel ($(X cli tail -1 /etc/resolv.conf))" || bad "DNS '$d'"
r=$(X cli curl -s -m120 -o /dev/null -w "%{size_download} %{speed_download}" http://files.lab/100mb.bin)
set -- $r; [ "$1" = 104857600 ] && ok "100 MB download: $(awk "BEGIN{printf \"%.0f\", $2*8/1e6}") Mbit/s" || bad "100MB: $r"
u=$(X cli curl -s -m60 --data-binary @$LAB/up5mb.bin http://files.lab/upload); [ "$u" = 5000000 ] && ok "5 MB upload" || bad "upload '$u'"
if [ -e /proc/net/if_inet6 ]; then
  i6=$(X cli curl -6 -s -m5 http://files.lab/ip); [ -n "$i6" ] && ok "IPv6 exit $i6" || bad "IPv6"
else echo "  SKIP  IPv6: disabled in this sandbox's kernel (ipv6.disable) — must be tested on real servers"; fi
leakcap_start 8; X cli curl -s -m5 http://files.lab/ip >/dev/null; X cli dig +short +time=2 files.lab >/dev/null; sleep 1
n=$(leakcap_stop); [ "$n" = 0 ] && ok "no packets outside the tunnel" || bad "$n leaked packets"

echo "== 2. Primary server IP becomes unreachable (silent drop, no FIN/RST)"
leakcap_start 60; L censor blackhole1; t=$(wait_traffic 200) && ok "traffic restored in ${t}s" || bad "no recovery"
ip=$(X cli curl -s -m5 http://files.lab/ip); [ "$ip" = 10.0.3.2 ] && ok "failed over to server 2 (other provider), exit IP $ip" || bad "exit IP '$ip'"
n=$(leakcap_stop); [ "$n" = 0 ] && ok "no leaks during failover" || bad "$n leaked packets during failover"
grep -aE "lost|CONNECTED" $LAB/client.log | tail -2 | sed 's/^/        /'

echo "== 3. Server->client freeze after 16 KB per connection (both providers)"
fresh_client; wait_connected 15 >/dev/null; L censor freeze16k-all
head -c 10485760 /tmp/labweb/100mb.bin > /tmp/labweb/10mb.bin
t0=$(now); r=$(X cli curl -s -m180 -o /dev/null -w "%{size_download} %{speed_download}" http://files.lab/10mb.bin); set -- $r
[ "$1" = 10485760 ] && ok "10 MB through 16 KB freeze: $(awk "BEGIN{printf \"%.1f\", $2*8/1e6}") Mbit/s, total $(el $t0 $(now))s" || bad "freeze download: $r"
grep -a -m1 "detected download freeze" $LAB/client.log | sed 's/^.*detected/        detected/'
echo "        connection budget now: $(st conn_budget_down) bytes"

echo "== 3b. Fresh client starting behind the 16 KB freeze"
fresh_client; L censor freeze16k-all; t=$(wait_connected 60) && ok "connected in ${t}s" || bad "no connect"
r=$(X cli curl -s -m180 -o /dev/null -w "%{size_download} %{speed_download}" http://files.lab/10mb.bin); set -- $r
[ "$1" = 10485760 ] && ok "10 MB: $(awk "BEGIN{printf \"%.1f\", $2*8/1e6}") Mbit/s" || bad "100MB: $r"

for th in 32 34 36; do
  echo "== 4. Client->server freeze after ${th} KB per connection"
  fresh_client; wait_connected 15 >/dev/null; L censor up${th}k
  t0=$(now); r=$(X cli curl -s -m180 --data-binary @$LAB/up5mb.bin http://files.lab/upload)
  [ "$r" = 5000000 ] && ok "5 MB upload through ${th} KB freeze in $(el $t0 $(now))s" || bad "upload through ${th}KB: '$r'"
  grep -a -m1 "detected upload freeze" $LAB/client.log | sed 's/^.*detected/        detected/'
done

echo "== 5. UDP blocked"
fresh_client; L censor noudp; t=$(wait_connected 15) && ok "connected with UDP blocked (${t}s; transport is TCP/TLS)" || bad "no connect"
d=$(X cli dig +short +time=2 +tries=2 files.lab); [ "$d" = 10.0.4.2 ] && ok "DNS (UDP) still works inside the tunnel" || bad "DNS '$d'"

echo "== 6. All servers unreachable: exact error + kill switch"
fresh_client; wait_connected 15 >/dev/null; L censor blackhole-all; t0=$(now)
for _ in $(seq 1 100); do [ "$(st state)" = error ] && break; sleep 0.2; done; echo "        error shown after $(el $t0 $(now))s"
s=$(st state); e=$(st error); [ "$s" = error ] && ok "state=error: $e" || bad "state '$s'"
python3 -c "import json;[print('        ',k,'->',v) for k,v in json.load(open('$LAB/status.json')).get('server_errors',{}).items()]"
X cli curl -s -m3 http://10.0.4.2/ip >/dev/null && bad "direct internet reachable (LEAK)" || ok "direct internet blocked (no bypass)"
L clear; t=$(wait_traffic 300) && ok "recovered automatically ${t}s after servers came back" || bad "no recovery"

echo "== 7. Cover site for anyone without a key (client stopped: an outside visitor)"
R stop-client
h=$(X cli curl -s --noproxy '*' -m5 --cacert $LAB/ca.pem --resolve photo-lab.lab:443:10.0.2.2 https://photo-lab.lab/ | head -c 200)
echo "$h" | grep -q "Северный свет" && ok "https://photo-lab.lab/ serves the cover site" || bad "cover: '$h'"

R stop-client; L clear
echo; [ $FAILS = 0 ] && echo "ALL TESTS PASSED" || echo "$FAILS FAILED"
