# FlowTrade backend on Oracle Cloud (Always Free)

Hosts the API at `api.flowtrade.wystone.tech`. Replaced Render
(`flowtrade-backend`, free plan), which spun the whole process down after
15 minutes of no traffic *and* capped monthly bandwidth low enough that a
keep-alive ping alone pushed it into a billing suspension (see git log
around 2026-08-08) — both are Render free-tier limits, not something wrong
with the app. Render is no longer in the picture at all.

## What actually runs (verified against the box, not a plan)

- **VM**: `VM.Standard.A1.Flex` (Ampere ARM64), **4 OCPU / 24 GB** — the
  full Always-Free A1 allowance on the tenancy. Region `ap-mumbai-1`.
  Image `Canonical-Ubuntu-26.04-aarch64`. Reserved public IP
  `92.4.82.160` (`flowtrade-backend-public-ip`).
- **Backend**: a single **Docker container** named `flowtrade-prod`, built
  from `backend/Dockerfile`, run with `--restart unless-stopped`,
  `--env-file`, and `-p 127.0.0.1:3000:3000` (published on loopback only —
  nothing reaches the app except through Caddy).
- **Caddy** on the box terminates TLS for `api.flowtrade.wystone.tech` and
  reverse-proxies to `localhost:3000`. Config is `/etc/caddy/Caddyfile`
  (matches this directory's `Caddyfile`). Caddy auto-provisions and renews
  the Let's Encrypt cert once DNS points at the box and 80/443 are
  reachable — no certbot step.

There is **no systemd service, no `/opt/flowtrade` binary, and no
`flowtrade` OS user**. An earlier version of this doc described that shape;
it was never applied. If you're looking at `flowtrade-backend.service` in
git history, that's why it was removed.

## What this does NOT change

`infra/mo-proxy` (the Motilal Oswal static-IP relay on AWS Lightsail,
`3.111.160.237`) stays exactly where it is. The backend reaches it via
`MOTILAL_PROXY_URL` regardless of where the backend itself runs — MO has
that Lightsail IP on file, so moving the backend does not require moving
the proxy.

The database is external and unaffected: the main DB is Supabase Postgres
via the Supavisor pooler (`aws-1-ap-northeast-2.pooler.supabase.com:5432`);
`market_bars` can optionally be split onto its own Postgres via
`MARKET_DATA_DATABASE_URL` (unset → it shares the main DB — see
`database.ConnectMarketData`).

---

## First-time setup

### 1. Provision the VM

OCI Console → **Compute → Instances → Create Instance** (or `oci compute
instance launch`):

- **Shape**: `VM.Standard.A1.Flex`. Set it to **4 OCPU / 24 GB** — the
  whole Always-Free A1 pool. The AMD micro shape (1/8 OCPU, 1 GB) is far
  too tight for the market-data collector + engine + connection pool. If
  A1 capacity is unavailable in the home region ("out of host capacity" is
  a common Always-Free error — retry, or try another Availability Domain).
- **Image**: Ubuntu 26.04 (aarch64).
- **Networking**: attach a public IP and reserve it (`oci network
  public-ip create --lifetime RESERVED`) so it survives a stop/start.
- **SSH key**: add your own public key at creation. The private key is
  gitignored (`*.pem` / `*.key` in the repo root `.gitignore`); keep it
  out of the tree or under `backend/` where the ignore rule catches it.

### 2. Open the firewall — two layers, both required

1. **OCI Security List / NSG** (Console → your VCN → Security Lists): add
   ingress for TCP **80** and **443** from `0.0.0.0/0`. 22 is open by
   default. Via CLI: `oci network security-list update --security-list-id
   <id> --ingress-security-rules file://ingress.json`.
2. **The VM's own iptables** — Oracle's Ubuntu images ship with a
   locked-down default `iptables`, separate from the Console security list;
   both must allow the port:
   ```bash
   sudo iptables -I INPUT -p tcp --dport 80 -j ACCEPT
   sudo iptables -I INPUT -p tcp --dport 443 -j ACCEPT
   sudo netfilter-persistent save   # or: sudo apt install iptables-persistent
   ```

### 3. Install Docker and Caddy

```bash
# Docker
sudo apt-get update
sudo apt-get install -y docker.io git
sudo systemctl enable --now docker
sudo usermod -aG docker ubuntu   # log out/in for this to take effect

# Caddy (official cloudsmith apt repo)
sudo apt-get install -y debian-keyring debian-archive-keyring apt-transport-https curl
curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/gpg.key' | sudo gpg --dearmor -o /usr/share/keyrings/caddy-stable-archive-keyring.gpg
curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/debian.deb.txt' | sudo tee /etc/apt/sources.list.d/caddy-stable.list
sudo apt-get update
sudo apt-get install -y caddy
```

Then copy this directory's `Caddyfile` to `/etc/caddy/Caddyfile` and
`sudo systemctl restart caddy`.

### 4. Environment file

The container's env is supplied by `--env-file`. `backend/.env.production`
(gitignored) is the local copy of record — keep it in sync with what's on
the box. Put the file somewhere durable on the VM:

```bash
scp -i <key> backend/.env.production ubuntu@92.4.82.160:/tmp/flowtrade-prod.env
ssh -i <key> ubuntu@92.4.82.160 'sudo mkdir -p /opt/flowtrade && sudo mv /tmp/flowtrade-prod.env /opt/flowtrade/flowtrade-prod.env && sudo chmod 600 /opt/flowtrade/flowtrade-prod.env'
```

> **Known rough edge:** the currently-running container was started with its
> env file at `/tmp/flowtrade-prod-final.env`. `--restart unless-stopped`
> bakes the env into the container at creation, so a reboot keeps the app
> running, but `/tmp` is wiped on reboot, so the *next* redeploy needs the
> file re-copied. Move it to `/opt/flowtrade/` on the next deploy and use
> that path below.

`JWT_SECRET` / `CREDENTIAL_ENCRYPTION_KEY` must stay byte-identical across
redeploys — changing `JWT_SECRET` silently forces **every** logged-in user
to sign in again the moment the new container starts (their refresh cookie
is a JWT signed with the old secret and no longer verifies); changing
`CREDENTIAL_ENCRYPTION_KEY` makes already-stored broker credentials
undecryptable. Because the value only lives in the gitignored
`backend/.env.production` and gets hand-copied to the box, this is easy to
get wrong — `deploy.sh` (see "Redeploying" below) fingerprints both secrets
against the running container and refuses to deploy on a mismatch. If you
ever see "everyone got logged out after a deploy", this is the first thing
to check.

`TRUSTED_PROXIES` must include the Docker bridge gateway the container sees
Caddy's forwarded requests coming from (`172.17.0.1/32` on the default
`bridge` network) so per-IP rate limits key on the real client, not on
Caddy.

### 5. Build and run the container

```bash
# On the box, from the backend source:
cd ~/flowtrade-backend/backend       # see "Redeploying" for how source gets here
sudo docker build -t flowtrade-api:v1 .
sudo docker run -d --name flowtrade-prod --restart unless-stopped \
  --env-file /opt/flowtrade/flowtrade-prod.env \
  -p 127.0.0.1:3000:3000 \
  flowtrade-api:v1
```

The app migrates its own schema on boot (`models.Migrate`, then
`database.Backfill()`); there is no separate migration step.

### 6. Cut over DNS

`wystone.tech`'s zone is in Cloudflare. Point the
`api.flowtrade.wystone.tech` A record at `92.4.82.160`, **DNS-only (grey
cloud, not proxied)** — Caddy needs the real client IP for its Let's
Encrypt HTTP-01 challenge and TLS termination.

```bash
curl -H "Host: api.flowtrade.wystone.tech" http://92.4.82.160/health
# once DNS has propagated:
curl https://api.flowtrade.wystone.tech/health
```

---

## Redeploying after a code change

No auto-deploy, no CI deploy step. From a clean checkout of the commit you
want live:

```bash
infra/oracle-vm/deploy.sh --key <path to the OCI ssh private key>
```

`deploy.sh` runs the same steps as the manual sequence below, plus two
guards:

- **Secret preflight** — SHA-256-fingerprints `JWT_SECRET` and
  `CREDENTIAL_ENCRYPTION_KEY` in `backend/.env.production` against the values
  baked into the running container, and aborts on a mismatch (pass
  `--allow-secret-change` only if the rotation is deliberate and you accept
  that every session is invalidated). This is the guard against
  "everyone got logged out after the deploy".
- **Health-gated swap with auto-rollback** — after the container swap it
  polls `https://api.flowtrade.wystone.tech/health`; if the new container
  isn't healthy within 90s it restores the previous image automatically.

It also copies the env file to the durable `/opt/flowtrade/` path (fixing
the `/tmp` rough edge noted above). Flags: `--ver`, `--host`, `--env`,
`--skip-build` (reuse an image already on the box — this is the rollback
path), `--dry-run`, `--yes`, `-h`.

### Manual sequence (what the script automates)

```bash
KEY=<path to the OCI ssh private key>
VER=v2   # bump each deploy so you can roll back by re-running an old tag

# 1. ship the backend source to the box
git archive --format=tar.gz -o /tmp/backend-src.tar.gz HEAD:backend
scp -i "$KEY" /tmp/backend-src.tar.gz ubuntu@92.4.82.160:/tmp/
ssh -i "$KEY" ubuntu@92.4.82.160 'rm -rf ~/flowtrade-backend && mkdir -p ~/flowtrade-backend/backend && tar xzf /tmp/backend-src.tar.gz -C ~/flowtrade-backend/backend'

# 2. build the new image on the box
ssh -i "$KEY" ubuntu@92.4.82.160 "cd ~/flowtrade-backend/backend && sudo docker build -t flowtrade-api:$VER ."

# 3. swap the container (drops the API for a few seconds — single binary,
#    no rolling deploy; fine outside a live engine tick)
ssh -i "$KEY" ubuntu@92.4.82.160 "sudo docker rm -f flowtrade-prod && sudo docker run -d --name flowtrade-prod --restart unless-stopped --env-file /opt/flowtrade/flowtrade-prod.env -p 127.0.0.1:3000:3000 flowtrade-api:$VER"

# 4. verify
curl -s https://api.flowtrade.wystone.tech/health
ssh -i "$KEY" ubuntu@92.4.82.160 "sudo docker logs flowtrade-prod --since 2m 2>&1 | grep -iE 'error|fatal|panic' | tail; sudo docker inspect flowtrade-prod --format 'Status={{.State.Status}} RestartCount={{.RestartCount}}'"
```

Roll back by re-running step 3 with a previous `flowtrade-api:vN` tag
(kept on the box until you `docker image prune`), or
`deploy.sh --key <key> --skip-build --ver <old tag>`.

The brief cutover gap in step 3 is expected and the frontend now rides it
out: `bootstrapAuth` in `frontend/src/lib/api/http.ts` retries a refresh
that fails only because the backend is momentarily unreachable, instead of
treating it as a dead session and redirecting to the login page.

## Operational notes

- **Logs**: `sudo docker logs flowtrade-prod` (structured JSON via zap).
  Caddy: `sudo journalctl -u caddy`.
- **Restart just the app**: `sudo docker restart flowtrade-prod`.
- **Resource check**: `sudo docker stats --no-stream flowtrade-prod`.
- The backtest and report schedulers, previously starved by Render's
  idle-spindown, now run to completion on this always-on box — check
  `docker logs` a day or two after a change for their normal completion
  lines.
- The old cron-job.org keep-alive ping (pointed at Render) is obsolete —
  remove it if it's still scheduled.
