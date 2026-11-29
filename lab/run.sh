#!/usr/bin/env bash
# start|stop the two lab servers and the client
ROOT="$(cd "$(dirname "$0")/.." && pwd)"; LAB=/tmp/svoylab; X() { ip netns exec "$@"; }
case "$1" in
  servers)
    for i in 1 2; do X srv$i "$ROOT/bin/svoy-server" -config $LAB/srv$i.json > $LAB/srv$i.log 2>&1 & echo $! > $LAB/srv$i.pid; done ;;
  client)
    pgrep -f "bin/svoy-client" >/dev/null && { echo "client already running"; exit 1; }
    X cli "$ROOT/bin/svoy-client" -config $LAB/client.json ${2:+-mode $2} ${3:+-server $3} > $LAB/client.log 2>&1 & echo $! > $LAB/client.pid ;;
  stop-client)
    pkill -TERM -f "bin/svoy-client" 2>/dev/null
    for _ in $(seq 1 50); do pgrep -f "bin/svoy-client" >/dev/null || break; sleep 0.1; done
    pkill -KILL -f "bin/svoy-client" 2>/dev/null; sleep 0.2 ;;
  stop) for p in $LAB/srv1.pid $LAB/srv2.pid $LAB/client.pid; do kill $(cat $p) 2>/dev/null; rm -f $p; done ;;
esac
