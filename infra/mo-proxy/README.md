# mo-proxy

A scoped HTTP CONNECT proxy that exists for exactly one reason: give
FlowTrade's backend (deployed on Render, which has no static outbound IP
on its free/default tier) a fixed, known source address for calls to
Motilal Oswal's API. Only MO's two API hosts can be reached through it;
everything else the backend calls (Supabase, Yahoo Finance) stays direct.

Runs on a dedicated AWS Lightsail "Nano" instance (`ruleforge-mo-api`,
`ap-south-1`/Mumbai) with a Lightsail static IP already attached
(`3.111.160.237` as of this writing — verify against `aws lightsail
get-static-ips` before trusting this doc over reality).

## Deploying / redeploying

```bash
# 1. Cross-compile for the box (Ubuntu 24.04, amd64)
cd infra/mo-proxy
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o mo-proxy-linux-amd64 .

# 2. Copy the binary up
scp -i <lightsail-key> mo-proxy-linux-amd64 ubuntu@<static-ip>:/tmp/

# 3. On the box: install it
sudo mkdir -p /opt/mo-proxy
sudo mv /tmp/mo-proxy-linux-amd64 /opt/mo-proxy/
sudo chmod +x /opt/mo-proxy/mo-proxy-linux-amd64
sudo useradd --system --no-create-home --shell /usr/sbin/nologin mo-proxy || true
sudo chown mo-proxy:mo-proxy /opt/mo-proxy/mo-proxy-linux-amd64

# 4. Env file (AUTH_TOKEN is the shared secret -- generate with
#    `openssl rand -hex 32`; this must match the password half of
#    MOTILAL_PROXY_URL on the backend side)
sudo tee /etc/mo-proxy.env > /dev/null <<'EOF'
LISTEN_ADDR=:8443
AUTH_TOKEN=<same value set in MOTILAL_PROXY_URL on the backend>
ALLOWED_HOSTS=openapi.motilaloswal.com,openapi.motilaloswaluat.com
EOF
sudo chmod 600 /etc/mo-proxy.env

# 5. systemd unit
sudo cp mo-proxy.service /etc/systemd/system/mo-proxy.service
sudo systemctl daemon-reload
sudo systemctl enable --now mo-proxy
sudo systemctl status mo-proxy
```

## Firewall

The Lightsail instance's default network rules only opened 22 (SSH) and
80 (HTTP, unused by this) publicly. Add an inbound rule for the proxy
port (8443 by default) via `aws lightsail open-instance-public-ports` or
the Lightsail console -- otherwise the backend can reach the box over SSH
but never over the proxy port itself.

## Backend-side configuration

Set on the backend (Render env vars, or `backend/.env.production`):

```
MOTILAL_PROXY_URL=http://mo:<AUTH_TOKEN>@<static-ip>:8443
MO_CLIENT_IP=<static-ip>
```

See `backend/internal/broker/motilaloswal/client.go`'s `Config.ProxyURL`
doc comment for how this gets used, and `RUNBOOK.md`'s "Motilal Oswal"
section for the full deploy story.

## Verifying it works

```bash
# From anywhere -- should tunnel through and get MO's real response
# (a 401/error is fine, it means the tunnel + TLS handshake worked;
# what you're checking is that this DOESN'T time out or get refused)
curl -x http://mo:<AUTH_TOKEN>@<static-ip>:8443 https://openapi.motilaloswal.com/ -v

# A disallowed host must be refused with 403, not tunneled
curl -x http://mo:<AUTH_TOKEN>@<static-ip>:8443 https://example.com/ -v
```

## Security notes

- `AUTH_TOKEN` is a bearer credential for this proxy -- treat it like any
  other secret (gitignored env files only, never committed, never in
  chat).
- The host allowlist is enforced server-side before any connection is
  dialed -- a leaked or guessed `AUTH_TOKEN` alone can't be used to relay
  traffic anywhere except MO's two documented API hosts.
- `systemd`'s `ProtectSystem=strict`/`ProtectHome=true`/`NoNewPrivileges`
  and a dedicated unprivileged `mo-proxy` system user limit what a bug in
  this ~150-line program could actually do to the box even in the worst
  case.
