# FlowTrade backend on Oracle Cloud (Always Free)

Replaces Render (`flowtrade-backend`, free plan) as the host for the API at
`api.flowtrade.wystone.tech`. Render's free plan spins the whole process down
after 15 minutes of no traffic *and* caps monthly bandwidth low enough that a
keep-alive ping alone pushed it over into a billing suspension (see git log
around 2026-08-08) -- both problems are Render free-tier limits, not
something wrong with the app. Oracle's Always Free tier gives a real
always-on VM with a far larger bandwidth allowance (up to 10TB/month
outbound, vs. whatever pushed Render's 5GB over in days).

Same deployment shape as `infra/mo-proxy` (a single static Go binary +
systemd, no Docker daemon on the box) -- not the Dockerfile Render used,
since a bare VM doesn't need the extra layer, and this project's own
precedent for "Go binary on a raw box" already exists in mo-proxy.

## What this does NOT change

`infra/mo-proxy` (the Motilal Oswal static-IP proxy on AWS Lightsail) stays
exactly where it is. The backend reaches it via `MOTILAL_PROXY_URL`
regardless of where the backend itself runs -- moving the backend off Render
does not require moving the MO proxy too.

The database (Supabase Postgres) is unaffected -- it's already external to
whatever runs the API.

## 1. Provision the VM (OCI Console, or `oci` CLI if you have API keys set up)

- **Shape**: `VM.Standard.A1.Flex` (Ampere ARM, Always Free gives 2 OCPU /
  12GB total across all A1 instances on the tenancy) -- far more headroom
  than the AMD micro shape (1/8 OCPU, 1GB RAM), which is too tight for this
  app's live market-data collector + engine + connection pool. If Ampere A1
  capacity is unavailable in your home region ("out of host capacity" is a
  known, common Always-Free error -- retry, or try a different Availability
  Domain), fall back to `VM.Standard.E2.1.Micro` (AMD micro, x86_64) and
  build with `GOARCH=amd64` instead of `arm64` below.
- **Image**: Ubuntu 24.04 (matches mo-proxy's box for consistency).
- **Networking**: attach a public IP. Note it down -- needed for DNS and for
  the security-list rule below.
- **SSH key**: add your own public key at creation time (or upload one
  after) -- there's no password login.

## 2. Open the firewall

Two layers to open, both required:

1. **OCI Security List / Network Security Group** (Console → your VCN →
   Security Lists): add ingress rules for TCP 80 and 443 from `0.0.0.0/0`.
   22 (SSH) is open by default on the default security list.
2. **The VM's own `iptables`/`ufw`** (Oracle's Ubuntu images ship with a
   fairly locked-down default `iptables`, separate from the Console-level
   security list -- both must allow the port or it's still blocked):
   ```bash
   sudo iptables -I INPUT -p tcp --dport 80 -j ACCEPT
   sudo iptables -I INPUT -p tcp --dport 443 -j ACCEPT
   sudo netfilter-persistent save   # or: sudo apt install iptables-persistent
   ```

## 3. Install Caddy (TLS termination + reverse proxy)

```bash
sudo apt update
sudo apt install -y debian-keyring debian-archive-keyring apt-transport-https curl
curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/gpg.key' | sudo gpg --dearmor -o /usr/share/keyrings/caddy-stable-archive-keyring.gpg
curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/debian.deb.txt' | sudo tee /etc/apt/sources.list.d/caddy-stable.list
sudo apt update
sudo apt install -y caddy
```

Then copy this directory's `Caddyfile` to `/etc/caddy/Caddyfile` and
`sudo systemctl reload caddy`. Caddy auto-provisions and renews the Let's
Encrypt cert for `api.flowtrade.wystone.tech` the moment DNS points at this
box and port 80/443 are reachable -- no manual certbot step.

## 4. Build and deploy the backend binary

```bash
# From the repo root, on your own machine -- cross-compile for the VM
cd backend
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o flowtrade-api ./cmd/api
# (GOARCH=amd64 instead if you ended up on the E2.1.Micro fallback shape)

scp flowtrade-api ubuntu@<vm-public-ip>:/tmp/
```

On the box:

```bash
sudo mkdir -p /opt/flowtrade
sudo mv /tmp/flowtrade-api /opt/flowtrade/
sudo chmod +x /opt/flowtrade/flowtrade-api
sudo useradd --system --no-create-home --shell /usr/sbin/nologin flowtrade || true
sudo chown flowtrade:flowtrade /opt/flowtrade/flowtrade-api

sudo cp flowtrade-backend.service /etc/systemd/system/flowtrade-backend.service
```

## 5. Environment file

Same keys currently set on Render (`backend/.env.production` locally has the
real values, gitignored -- never commit this file):

```bash
sudo tee /etc/flowtrade-backend.env > /dev/null <<'EOF'
EARLY_ACCESS_MODE=...
EARLY_ACCESS_OWNER_EMAIL=...
MO_CLIENT_DEVICE_ID=...
MO_CLIENT_IP=...
MOTILAL_PROXY_URL=...
MOTILAL_ENVIRONMENT=...
MOTILAL_APP_SECRET=...
MOTILAL_APP_KEY=...
STATIC_IP_CONFIRMED=...
BREVO_API_KEY=...
SMTP_FROM=...
SMTP_PASSWORD=...
SMTP_USERNAME=...
SMTP_PORT=...
SMTP_HOST=...
CREDENTIAL_ENCRYPTION_KEY=...
JWT_SECRET=...
DATABASE_URL=...
PUBLIC_APP_URL=https://flowtrade.wystone.tech
CORS_ALLOWED_ORIGINS=https://flowtrade.wystone.tech
ENVIRONMENT=production
EOF
sudo chmod 600 /etc/flowtrade-backend.env
```

`JWT_SECRET`/`CREDENTIAL_ENCRYPTION_KEY` MUST be the exact same values Render
was using -- changing them invalidates every existing session/refresh token
and breaks decrypting already-stored broker credentials. Pull the real
values from Render's dashboard (Environment tab) or `backend/.env.production`,
don't regenerate them.

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now flowtrade-backend
sudo systemctl status flowtrade-backend
journalctl -u flowtrade-backend -f   # tail logs
```

## 6. Cut over DNS

`wystone.tech`'s zone is in Cloudflare (same account the frontend Worker and
`mo-proxy`'s doc reference). Update the `api.flowtrade.wystone.tech` DNS
record (Cloudflare dashboard, or `wrangler`/API) from Render's target to
this VM's public IP, **DNS-only (grey cloud, not orange-clouded/proxied)**
-- Caddy needs to see the real client for its own Let's Encrypt HTTP-01
challenge and TLS termination; proxying it through Cloudflare too would
double up TLS termination for no benefit here.

Verify before fully cutting over:
```bash
curl -H "Host: api.flowtrade.wystone.tech" http://<vm-public-ip>/health
# once DNS has propagated:
curl https://api.flowtrade.wystone.tech/health
```

Keep the Render service around (even suspended) until this is confirmed
working end-to-end in a real browser session -- cheap rollback if something
about the new box doesn't check out immediately.

## 7. After cutover

- Remove the cron-job.org keep-alive ping pointed at Render -- no longer
  needed on an always-on box, and no reason to keep spending its free quota.
- The backtest scheduler and report scheduler (both previously starved by
  Render's restarts) should finally get to run to completion -- worth
  checking `journalctl -u flowtrade-backend` a day or two after cutover for
  their normal "sweep complete" log lines.
