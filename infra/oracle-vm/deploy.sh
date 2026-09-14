#!/usr/bin/env bash
#
# One-command redeploy for the FlowTrade backend on the OCI VM.
#
# This is the "Redeploying after a code change" sequence from README.md with
# two guards the hand-run version didn't have:
#
#   1. SECRET PREFLIGHT.  JWT_SECRET and CREDENTIAL_ENCRYPTION_KEY MUST be
#      byte-identical across redeploys.  A changed JWT_SECRET invalidates
#      every session the instant the new container comes up -- every
#      logged-in user is silently forced to log in again -- and a changed
#      CREDENTIAL_ENCRYPTION_KEY makes every already-stored broker credential
#      undecryptable.  This compares the values in the env file about to be
#      shipped against the values baked into the container currently running
#      on the box, and refuses to deploy on a mismatch unless you pass
#      --allow-secret-change.  (It compares SHA-256 fingerprints, never the
#      secrets themselves.)
#
#   2. HEALTH-GATED SWAP WITH AUTO-ROLLBACK.  After the container swap,
#      /health is polled through Caddy.  If it doesn't come up healthy within
#      the timeout, the previously-running image is put back automatically,
#      so a bad build is a ~1 minute blip instead of an outage that needs
#      someone to notice and hand-roll-back.
#
# It does NOT remove the brief cutover gap itself (single binary, one
# container, no rolling deploy).  The frontend tolerates that gap now:
# bootstrapAuth retries a refresh that fails only because the backend is
# briefly unreachable rather than treating it as a dead session -- see
# frontend/src/lib/api/http.ts.  This script only makes the gap bounded and a
# failed deploy self-healing.
#
# Usage:
#   infra/oracle-vm/deploy.sh --key ~/.ssh/oci_flowtrade [options]
#
# Options:
#   --key PATH            SSH private key for the box (required)
#   --host USER@IP        default: ubuntu@92.4.82.160
#   --env PATH            local env file of record (default: backend/.env.production)
#   --ver TAG             image tag (default: v-YYYYmmdd-HHMMSS)
#   --allow-secret-change proceed even if JWT_SECRET / CREDENTIAL_ENCRYPTION_KEY
#                         differ from the running container (you accept that
#                         every session is invalidated)
#   --skip-build          reuse the image tag already on the box (rollback / retry)
#   --yes                 don't prompt for confirmation
#   --dry-run             print what would happen, make no changes
#
set -euo pipefail

# --- defaults ---------------------------------------------------------------
HOST="ubuntu@92.4.82.160"
ENV_FILE="backend/.env.production"
REMOTE_ENV="/opt/flowtrade/flowtrade-prod.env"
CONTAINER="flowtrade-prod"
PORT_MAP="127.0.0.1:3000:3000"
API="https://api.flowtrade.wystone.tech"
# Raised 90->240 on 2026-09-15 after a real near-miss: GORM's AutoMigrate
# issues its schema-introspection queries one at a time (each ~200-600ms
# against Supabase's pooler), and there are more of them now than when 90s
# was set -- this session alone added several new model columns. Both the
# primary swap AND its own auto-rollback exceeded 90s and were reported as
# failed, even though both containers came up fine ~30-60s later on their
# own. 240s gives real margin without turning a genuinely stuck container
# into a multi-minute wait before rollback kicks in.
HEALTH_TIMEOUT_S=240
KEY=""
VER=""
ALLOW_SECRET_CHANGE=0
SKIP_BUILD=0
ASSUME_YES=0
DRY_RUN=0

# --- arg parsing ----------------------------------------------------------
while [[ $# -gt 0 ]]; do
  case "$1" in
    --key) KEY="$2"; shift 2 ;;
    --host) HOST="$2"; shift 2 ;;
    --env) ENV_FILE="$2"; shift 2 ;;
    --ver) VER="$2"; shift 2 ;;
    --allow-secret-change) ALLOW_SECRET_CHANGE=1; shift ;;
    --skip-build) SKIP_BUILD=1; shift ;;
    --yes) ASSUME_YES=1; shift ;;
    --dry-run) DRY_RUN=1; shift ;;
    -h|--help) sed -n '2,45p' "$0"; exit 0 ;;
    *) echo "unknown option: $1" >&2; exit 2 ;;
  esac
done

die() { echo "error: $*" >&2; exit 1; }
say() { echo "==> $*"; }
run() { if [[ $DRY_RUN -eq 1 ]]; then echo "  [dry-run] $*"; else eval "$*"; fi; }
# wait_for_health polls $API/health every 3s for up to HEALTH_TIMEOUT_S,
# returning 0 the moment it responds and 1 if the deadline passes. Shared by
# both the primary swap and the rollback path below -- these used to have
# two SEPARATE timeouts (this one, and a hardcoded 60s/20-try loop in the
# rollback), which is exactly how the 2026-09-15 incident happened: the
# rollback gave up on its own shorter clock before the container it had
# just started even finished booting, well before the primary timeout (also
# too short at the time) would have. One knob, one behavior, everywhere.
wait_for_health() {
  local deadline=$(( SECONDS + HEALTH_TIMEOUT_S ))
  while (( SECONDS < deadline )); do
    curl -fsS --max-time 5 "${API}/health" >/dev/null 2>&1 && return 0
    sleep 3
  done
  return 1
}

[[ -n "$KEY" ]] || die "--key is required"
[[ -f "$KEY" ]] || die "SSH key not found: $KEY"
[[ -f "$ENV_FILE" ]] || die "env file not found: $ENV_FILE (this is the gitignored local copy of record -- see README.md step 4)"
command -v git >/dev/null || die "git not on PATH"

SSH=(ssh -i "$KEY" -o BatchMode=yes -o ConnectTimeout=10 "$HOST")
SCP=(scp -i "$KEY" -o BatchMode=yes -o ConnectTimeout=10)
[[ -z "$VER" ]] && VER="v-$(date +%Y%m%d-%H%M%S)"

# --- secret fingerprinting ----------------------------------------------
# Print "<len> <sha256>" for the value of KEY=... in a file, or "-" if absent.
fingerprint_from_file() {
  local file="$1" key="$2" val
  val="$(grep -E "^${key}=" "$file" | head -n1 | sed -E "s/^${key}=//; s/^\"(.*)\"$/\1/; s/^'(.*)'$/\1/")"
  [[ -z "$val" ]] && { echo "-"; return; }
  printf '%s %s' "$(printf '%s' "$val" | wc -c | tr -d ' ')" "$(printf '%s' "$val" | sha256sum | cut -c1-16)"
}

say "Preflight: comparing JWT_SECRET / CREDENTIAL_ENCRYPTION_KEY against the running container"
RUNNING_ENV="$("${SSH[@]}" "sudo docker inspect --format '{{range .Config.Env}}{{println .}}{{end}}' ${CONTAINER} 2>/dev/null || true")"

if [[ -z "$RUNNING_ENV" ]]; then
  echo "  no container named ${CONTAINER} is running on the box -- skipping the secret comparison (first deploy, or the app is currently down)."
else
  mismatch=0
  for k in JWT_SECRET CREDENTIAL_ENCRYPTION_KEY; do
    local_fp="$(fingerprint_from_file "$ENV_FILE" "$k")"
    remote_val="$(printf '%s\n' "$RUNNING_ENV" | grep -E "^${k}=" | head -n1 | sed -E "s/^${k}=//")"
    if [[ -z "$remote_val" ]]; then
      remote_fp="-"
    else
      remote_fp="$(printf '%s' "$remote_val" | wc -c | tr -d ' ') $(printf '%s' "$remote_val" | sha256sum | cut -c1-16)"
    fi
    if [[ "$local_fp" == "$remote_fp" ]]; then
      echo "  $k: match ($local_fp)"
    else
      echo "  $k: MISMATCH  new=[$local_fp]  running=[$remote_fp]"
      mismatch=1
    fi
  done
  if [[ $mismatch -eq 1 ]]; then
    if [[ $ALLOW_SECRET_CHANGE -eq 1 ]]; then
      echo "  --allow-secret-change given: proceeding. Every logged-in session will be invalidated when the new container starts."
    else
      die "one or more session-critical secrets differ from the running container.
       Deploying this would force every user to log in again (and, for
       CREDENTIAL_ENCRYPTION_KEY, break stored broker credentials).
       Fix ${ENV_FILE} to match the box, or pass --allow-secret-change if the
       rotation is intentional."
    fi
  fi
fi

# --- confirm ------------------------------------------------------------
PREV_IMAGE="$("${SSH[@]}" "sudo docker inspect --format '{{.Config.Image}}' ${CONTAINER} 2>/dev/null || true")"
say "Plan"
echo "  host        : $HOST"
echo "  new image   : flowtrade-api:$VER  (build on box: $([[ $SKIP_BUILD -eq 1 ]] && echo no || echo yes))"
echo "  rollback to : ${PREV_IMAGE:-<none - no container running>}"
echo "  env file    : $ENV_FILE  ->  $REMOTE_ENV"
echo "  health gate : ${API}/health, ${HEALTH_TIMEOUT_S}s"
if [[ $ASSUME_YES -ne 1 && $DRY_RUN -ne 1 ]]; then
  read -r -p "Proceed? [y/N] " ans
  [[ "$ans" == "y" || "$ans" == "Y" ]] || die "aborted"
fi

# --- ship source + build ----------------------------------------------
if [[ $SKIP_BUILD -eq 0 ]]; then
  say "Shipping backend source at HEAD to the box"
  TARBALL="$(mktemp -t ft-backend-src-XXXX.tgz)"
  trap 'rm -f "$TARBALL"' EXIT
  run "git archive --format=tar.gz -o '$TARBALL' HEAD:backend"
  run "${SCP[*]} '$TARBALL' '$HOST:/tmp/ft-backend-src.tgz'"
  run "${SSH[*]} 'rm -rf ~/flowtrade-backend && mkdir -p ~/flowtrade-backend/backend && tar xzf /tmp/ft-backend-src.tgz -C ~/flowtrade-backend/backend'"

  say "Building flowtrade-api:$VER on the box (app stays up during the build)"
  run "${SSH[*]} 'cd ~/flowtrade-backend/backend && sudo docker build -t flowtrade-api:$VER .'"
fi

# --- durable env file ----------------------------------------------------
say "Placing the env file at the durable path $REMOTE_ENV"
run "${SCP[*]} '$ENV_FILE' '$HOST:/tmp/ft-prod.env'"
run "${SSH[*]} 'sudo mkdir -p /opt/flowtrade && sudo mv /tmp/ft-prod.env $REMOTE_ENV && sudo chmod 600 $REMOTE_ENV'"

# --- swap --------------------------------------------------------------
say "Swapping the container (API drops for a few seconds here)"
run "${SSH[*]} 'sudo docker rm -f ${CONTAINER} 2>/dev/null || true; sudo docker run -d --name ${CONTAINER} --restart unless-stopped --env-file ${REMOTE_ENV} -p ${PORT_MAP} flowtrade-api:${VER}'"

# --- health gate -----------------------------------------------------
if [[ $DRY_RUN -eq 1 ]]; then
  say "dry-run: skipping health gate"
  exit 0
fi

say "Waiting for ${API}/health (up to ${HEALTH_TIMEOUT_S}s)"
if wait_for_health; then
  say "Healthy. Deploy of flowtrade-api:$VER complete."
  "${SSH[@]}" "sudo docker logs ${CONTAINER} --since 2m 2>&1 | grep -iE 'error|fatal|panic' | tail -n 20; sudo docker inspect ${CONTAINER} --format 'Status={{.State.Status}} RestartCount={{.RestartCount}}'"
  exit 0
fi

echo "!!  ${API}/health did not come up within ${HEALTH_TIMEOUT_S}s" >&2
"${SSH[@]}" "sudo docker logs ${CONTAINER} --since 3m 2>&1 | tail -n 40" || true

if [[ -z "$PREV_IMAGE" ]]; then
  die "no previous image to roll back to. The new container is up but unhealthy -- investigate on the box."
fi

say "Rolling back to $PREV_IMAGE"
"${SSH[@]}" "sudo docker rm -f ${CONTAINER} 2>/dev/null || true; sudo docker run -d --name ${CONTAINER} --restart unless-stopped --env-file ${REMOTE_ENV} -p ${PORT_MAP} ${PREV_IMAGE}"
say "Waiting for ${API}/health (up to ${HEALTH_TIMEOUT_S}s)"
if wait_for_health; then
  say "Rolled back; ${API}/health is up again."
  exit 1
fi
die "rollback container started but ${API}/health is still down after ${HEALTH_TIMEOUT_S}s -- investigate on the box."
