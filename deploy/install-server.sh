#!/usr/bin/env bash
# Install or update a Svoy VPN server on Ubuntu 22.04 / 24.04.
#
#   sudo SITE=games ./deploy/install-server.sh <domain> <email>
#
# SITE: photo | games | kitchen | walks  (a different one on every server)
# The domain's A record must already point to this server; ports 80 and 443 open.
set -euo pipefail
DOMAIN="${1:?usage: SITE=games $0 <domain> <email>}"
EMAIL="${2:?usage: SITE=games $0 <domain> <email>}"
SITE="${SITE:-games}"
HERE="$(cd "$(dirname "$0")/.." && pwd)"
WEB=/var/www/svoy-site

say() { printf '\n==> %s\n' "$*"; }
[ "$(id -u)" = 0 ] || { echo "run as root (sudo)"; exit 1; }
[ -d "$HERE/sites/$SITE" ] || { echo "unknown SITE=$SITE (photo|games|kitchen|walks)"; exit 1; }
case "$(uname -m)" in x86_64) ARCH=amd64 ;; aarch64|arm64) ARCH=arm64 ;; *) echo "unsupported CPU $(uname -m)"; exit 1 ;; esac
case "$SITE" in photo) NAME="Северный свет";; games) NAME="Тихие головоломки";; kitchen) NAME="Медленная кухня";; walks) NAME="Тихие маршруты";; esac

say "Checking DNS for $DOMAIN"
MYIP=$(curl -4 -s --max-time 5 https://api.ipify.org || true)
DNSIP=$( (getent ahostsv4 "$DOMAIN" || true) | awk 'NR==1{print $1}')
[ -n "$DNSIP" ] || DNSIP=$( (curl -s --max-time 8 -H "accept: application/dns-json" "https://dns.google/resolve?name=$DOMAIN&type=A" || true) | grep -o '"data":"[0-9.]*"' | head -1 | cut -d'"' -f4 || true)
echo "this server: ${MYIP:-unknown}, $DOMAIN -> ${DNSIP:-not found}"
if [ -n "$MYIP" ] && [ "$MYIP" != "$DNSIP" ]; then
  echo "ERROR: $DOMAIN does not point to this server yet. Fix the A record and retry."; exit 1
fi

say "Installing packages"
apt-get update -qq
DEBIAN_FRONTEND=noninteractive apt-get install -y -qq iproute2 iptables certbot curl >/dev/null

say "Installing binaries"
systemctl stop svoy-server 2>/dev/null || true
for b in svoy-server svoy-ctl svoy-keygen svoy-client; do install -m 0755 "$HERE/bin/linux-$ARCH/$b" /usr/local/bin/$b; done
mkdir -p /etc/svoy /var/lib/svoy "$WEB"
chmod 700 /etc/svoy /var/lib/svoy

say "Cover website: $SITE ($NAME)"
rm -rf "${WEB:?}"/*
cp -r "$HERE/sites/$SITE/." "$WEB/"
mkdir -p "$WEB/.well-known/acme-challenge"

if command -v ufw >/dev/null && ufw status | grep -q "Status: active"; then
  say "Opening ports 80, 443 in ufw"; ufw allow 80/tcp >/dev/null; ufw allow 443/tcp >/dev/null
fi

say "Certificate (Let's Encrypt)"
if [ ! -f "/etc/letsencrypt/live/$DOMAIN/fullchain.pem" ]; then
  certbot certonly --standalone --non-interactive --agree-tos -m "$EMAIL" -d "$DOMAIN"
fi
# Renew through the server's own port 80 (webroot): no downtime, and the
# server reloads the renewed certificate by itself.
RC="/etc/letsencrypt/renewal/$DOMAIN.conf"
if grep -q "authenticator = standalone" "$RC"; then
  sed -i "s|authenticator = standalone|authenticator = webroot|" "$RC"
  grep -q "^webroot_path" "$RC" || sed -i "/^\[renewalparams\]/a webroot_path = $WEB," "$RC"
  grep -q "webroot_map" "$RC" || printf '\n[[webroot_map]]\n%s = %s\n' "$DOMAIN" "$WEB" >> "$RC"
fi

say "Server config"
if [ ! -f /etc/svoy/server.json ]; then
  cat > /etc/svoy/server.json <<J
{
  "listen": ":443",
  "http_listen": ":80",
  "cert_file": "/etc/letsencrypt/live/$DOMAIN/fullchain.pem",
  "key_file": "/etc/letsencrypt/live/$DOMAIN/privkey.pem",
  "tun_name": "svoy0",
  "net4": "10.77.0.0/24",
  "net6": "fd77::/64",
  "mtu": 1380,
  "dns_upstream": ["1.1.1.1:53", "8.8.8.8:53"],
  "decoy_dir": "$WEB",
  "site_name": "$NAME",
  "signup_file": "/var/lib/svoy/signups.jsonl",
  "status_listen": "127.0.0.1:7070",
  "setup_nat": true,
  "clients": []
}
J
  chmod 600 /etc/svoy/server.json
  echo "created /etc/svoy/server.json (no devices yet)"
else
  echo "keeping existing /etc/svoy/server.json"
fi

say "Kernel tuning"
cat > /etc/sysctl.d/90-svoy.conf <<S
net.ipv4.ip_forward=1
net.ipv6.conf.all.forwarding=1
net.core.default_qdisc=fq
net.ipv4.tcp_congestion_control=bbr
net.ipv4.tcp_fin_timeout=15
net.ipv4.ip_local_port_range=10240 65000
S
sysctl -q --system >/dev/null 2>&1 || true

say "Service"
install -m 0644 "$HERE/deploy/svoy-server.service" /etc/systemd/system/svoy-server.service
systemctl daemon-reload
systemctl enable --now svoy-server
sleep 2

say "Checks"
ok=1
systemctl is-active --quiet svoy-server && echo "OK  service running" || { echo "FAIL service not running:"; journalctl -u svoy-server -n 20 --no-pager; ok=0; }
code=$(curl -s --noproxy '*' -o /dev/null -w '%{http_code}' --max-time 10 --resolve "$DOMAIN:443:127.0.0.1" "https://$DOMAIN/" || true)
[ "$code" = 200 ] && echo "OK  https://$DOMAIN/ shows the cover site" || { echo "FAIL cover site returned $code"; ok=0; }
code=$(curl -s --noproxy '*' -o /dev/null -w '%{http_code}' --max-time 10 --resolve "$DOMAIN:80:127.0.0.1" "http://$DOMAIN/" || true)
[ "$code" = 301 ] && echo "OK  http:// redirects to https://" || { echo "FAIL http returned $code"; ok=0; }
curl -s --noproxy '*' --max-time 5 http://127.0.0.1:7070/ >/dev/null && echo "OK  status endpoint" || { echo "FAIL status endpoint"; ok=0; }
certbot renew --dry-run --cert-name "$DOMAIN" >/dev/null 2>&1 && echo "OK  certificate renewal works" || echo "WARN certificate renewal dry-run failed (check: certbot renew --dry-run)"

if [ $ok = 1 ]; then
  cat <<T

Done. Next:
  1. Add a device on the FIRST server:   svoy-ctl add --name ivan-phone
  2. Repeat the printed command on every other server, then on each: systemctl restart svoy-server
  3. Replace [EMAIL ДЛЯ СВЯЗИ] in $WEB/privacy.html
T
else
  exit 1
fi
