#!/usr/bin/env bash
# Installs NOCOne for production behind this server's nginx, on loopback only, with its own
# database, metric store, key and administrator. Other nginx sites are left as they are.
# Safe to run again. Usage, as root:
#   deploy/install-public.sh DOMAIN PACKAGE.deb VICTORIA_METRICS_BINARY
set -euo pipefail

DOMAIN="${1:?domain}"
PACKAGE="${2:?path to the .deb}"
VM_BINARY="${3:?path to the victoria-metrics binary}"
[ "$(id -u)" = 0 ] || { echo "Run this as root." >&2; exit 1; }
PUBLIC_IP="$(ip -4 -o addr show scope global | awk '{print $4}' | cut -d/ -f1 | head -1)"
SITE="/etc/nginx/sites-available/nocone"
PASSWORD_FILE="/root/nocone-admin-password.txt"

echo "== Package"
dpkg -i "$PACKAGE"

echo "== Database"
systemctl is-active --quiet postgresql || { echo "PostgreSQL isn't running." >&2; exit 1; }
if [ ! -f /etc/nocone/nocone.env ]; then
  DB_PASSWORD="$(head -c 24 /dev/urandom | base64 | tr -dc 'A-Za-z0-9')"
  sudo -u postgres psql -q -v ON_ERROR_STOP=1 -c "CREATE ROLE nocone LOGIN PASSWORD '$DB_PASSWORD'"
  sudo -u postgres psql -q -v ON_ERROR_STOP=1 -c "CREATE DATABASE nocone OWNER nocone"
  # Listeners for device traffic stay off until someone decides which networks may reach them.
  cat > /etc/nocone/nocone.env <<ENV
NOCONE_DATABASE_URL=postgres://nocone:$DB_PASSWORD@127.0.0.1:5432/nocone?sslmode=disable
NOCONE_VM_URL=http://127.0.0.1:8429
NOCONE_SECRET_KEY_FILE=/etc/nocone/secret.key
NOCONE_LISTEN=127.0.0.1:8090
NOCONE_COOKIE_SECURE=true
NOCONE_TRUSTED_PROXIES=127.0.0.1/32
# A hosted server: notification channels and service checks may not reach private addresses,
# which here are the provider's own network.
NOCONE_OUTBOUND_BLOCK_PRIVATE=true
NOCONE_SYSLOG_UDP=
NOCONE_SYSLOG_TCP=
NOCONE_TRAP_LISTEN=
NOCONE_METRIC_SPOOL=/var/lib/nocone/metric-spool
ENV
fi
[ -f /etc/nocone/secret.key ] || head -c 32 /dev/urandom | base64 > /etc/nocone/secret.key
chown -R nocone:nocone /etc/nocone
chmod 750 /etc/nocone
chmod 640 /etc/nocone/*

echo "== Metric store and service"
install -m 755 "$VM_BINARY" /usr/local/bin/victoria-metrics
VM_UNIT=/etc/systemd/system/victoria-metrics.service
VM_BEFORE=$(cat "$VM_UNIT" 2>/dev/null || true)
cat > "$VM_UNIT" <<'UNIT'
[Unit]
Description=VictoriaMetrics for NOCOne
After=network-online.target

[Service]
User=nocone
Group=nocone
StateDirectory=nocone-vm
ExecStart=/usr/local/bin/victoria-metrics -storageDataPath=/var/lib/nocone-vm -httpListenAddr=127.0.0.1:8429 -retentionPeriod=100y -storage.minFreeDiskSpaceBytes=1GB
Restart=on-failure
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true

[Install]
WantedBy=multi-user.target
UNIT
systemctl daemon-reload
systemctl enable --now victoria-metrics
# A running service keeps its old settings until it's restarted.
if [ -n "$VM_BEFORE" ] && [ "$VM_BEFORE" != "$(cat "$VM_UNIT")" ]; then
  systemctl restart victoria-metrics
fi
systemctl enable nocone
systemctl restart nocone
for _ in $(seq 1 30); do
  curl -fs -o /dev/null http://127.0.0.1:8090/readyz && break
  sleep 1
done
curl -fs -o /dev/null http://127.0.0.1:8090/readyz || {
  journalctl -u nocone -n 30 --no-pager
  echo "NOCOne didn't become ready, so nginx wasn't changed." >&2
  exit 1
}

echo "== Administrator"
if [ ! -f "$PASSWORD_FILE" ]; then
  umask 077
  sudo -u nocone sh -c 'set -a; . /etc/nocone/nocone.env; nocone user create --username admin --platform-admin' > "$PASSWORD_FILE"
  # The generated password only gets someone in once: they must choose their own at first sign-in.
  sudo -u postgres psql -q -d nocone -c "UPDATE users SET must_change_password = true WHERE username = 'admin'"
fi

echo "== Certificate"
mkdir -p /var/www/letsencrypt
if [ ! -d "/etc/letsencrypt/live/$DOMAIN" ]; then
  cat > "$SITE" <<NGINX
server {
    listen $PUBLIC_IP:80;
    server_name $DOMAIN;
    location /.well-known/acme-challenge/ { root /var/www/letsencrypt; }
    location / { return 301 https://\$host\$request_uri; }
}
NGINX
  ln -sfn "$SITE" /etc/nginx/sites-enabled/nocone
  nginx -t
  systemctl reload nginx
  certbot certonly --webroot -w /var/www/letsencrypt -d "$DOMAIN" --non-interactive --agree-tos
fi

echo "== Site"
cat > "$SITE" <<NGINX
# NOCOne, installed by deploy/install-public.sh.
server {
    listen $PUBLIC_IP:80;
    server_name $DOMAIN;
    location /.well-known/acme-challenge/ { root /var/www/letsencrypt; }
    location / { return 301 https://\$host\$request_uri; }
}

server {
    listen $PUBLIC_IP:443 ssl http2;
    server_name $DOMAIN;

    ssl_certificate     /etc/letsencrypt/live/$DOMAIN/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/$DOMAIN/privkey.pem;
    ssl_protocols TLSv1.2 TLSv1.3;
    ssl_prefer_server_ciphers off;
    ssl_session_cache shared:nocone:10m;
    ssl_session_timeout 1d;
    server_tokens off;
    client_max_body_size 10m;

    location / {
        proxy_pass http://127.0.0.1:8090;
        proxy_http_version 1.1;
        proxy_set_header Host \$host;
        # Replaced rather than added to, so that a visitor can't fake their address.
        proxy_set_header X-Forwarded-For \$remote_addr;
        proxy_set_header X-Forwarded-Proto https;
        proxy_read_timeout 120s;
    }
}
NGINX
ln -sfn "$SITE" /etc/nginx/sites-enabled/nocone
nginx -t
systemctl reload nginx

echo "== Check"
sleep 1
curl -s -o /dev/null -w "https://$DOMAIN/ %{http_code}\n" "https://$DOMAIN/"
systemctl is-active postgresql victoria-metrics nocone nginx
echo
echo "Sign in at https://$DOMAIN as admin. The password is in $PASSWORD_FILE, and you'll be asked to change it."
echo "Back up /etc/nocone/secret.key: without it, stored device credentials can't be read."
