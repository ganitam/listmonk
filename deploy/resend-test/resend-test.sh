#!/usr/bin/env bash
# Spin up a throwaway listmonk (built from your branch's image) and test the
# Resend sender end to end. Never touches your real listmonk or its database.
#
#   ./resend-test.sh up   <dockerhub-user>/listmonk:sha-xxxxxxx
#   ./resend-test.sh send <your-email> [from-address]
#   ./resend-test.sh logs
#   ./resend-test.sh down
set -euo pipefail
cd "$(dirname "$0")"

PORT="${PORT:-9001}"
BASE="http://127.0.0.1:${PORT}"
ENV_FILE=".env"
MESSENGER="resendtest"   # the name the Resend sender is registered under

die()  { echo "ERROR: $*" >&2; exit 1; }
info() { echo "==> $*"; }
need() { command -v "$1" >/dev/null 2>&1 || die "'$1' is not installed (try: sudo apt install $1)"; }
rand() { head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n'; }

compose() { PORT="$PORT" docker compose --env-file "$ENV_FILE" "$@"; }

# Read KEY=value from the env file.
getenv() { [ -f "$ENV_FILE" ] && sed -n "s/^$1=//p" "$ENV_FILE" | tail -1 || true; }
# Set KEY=value in the env file (replace or append).
setenv() {
  touch "$ENV_FILE"; chmod 600 "$ENV_FILE"
  if grep -q "^$1=" "$ENV_FILE"; then
    grep -v "^$1=" "$ENV_FILE" > "$ENV_FILE.tmp"; mv "$ENV_FILE.tmp" "$ENV_FILE"; chmod 600 "$ENV_FILE"
  fi
  echo "$1=$2" >> "$ENV_FILE"
}

app_state() {  # running / exited / restarting / "" when there is no container
  local id; id=$(compose ps -aq app 2>/dev/null | head -1)
  [ -n "$id" ] && docker inspect -f '{{.State.Status}}' "$id" 2>/dev/null || true
}

show_app_logs() { echo "--- last lines of the app log ---" >&2; compose logs --tail 40 app >&2 2>&1 || true; echo "---------------------------------" >&2; }

wait_for() {  # wait_for <seconds> <description> <command...>
  local secs="$1" what="$2"; shift 2
  local i=0
  echo "    waiting for $what (can take a minute on first start)..."
  while ! "$@" >/dev/null 2>&1; do
    i=$((i + 2))
    if [ "$(app_state)" = "exited" ]; then show_app_logs; die "the app container stopped while waiting for: $what"; fi
    if [ "$i" -ge "$secs" ]; then show_app_logs; die "timed out after ${secs}s waiting for: $what"; fi
    [ $((i % 10)) -eq 0 ] && echo "    ...still waiting (${i}s)"
    sleep 2
  done
}

# /health is the public endpoint. (/api/health needs a login, so it can't be used before we have a token.)
healthy() { curl -fsS --max-time 3 "$BASE/health"; }

# Authenticated API call. Prints the body, fails on a non-2xx status.
api() {  # api METHOD PATH [JSON]
  local method="$1" path="$2" data="${3:-}" out code
  local auth; auth="token $(getenv API_USER):$(getenv API_TOKEN)"
  if [ -n "$data" ]; then
    out=$(curl -sS --max-time 30 -w $'\n%{http_code}' -X "$method" -H "Authorization: $auth" \
      -H 'Content-Type: application/json' --data "$data" "$BASE$path")
  else
    out=$(curl -sS --max-time 30 -w $'\n%{http_code}' -X "$method" -H "Authorization: $auth" "$BASE$path")
  fi
  code="${out##*$'\n'}"; out="${out%$'\n'*}"
  case "$code" in 2??) printf '%s' "$out" ;; *) die "$method $path returned HTTP $code: $out" ;; esac
}

json_get() {  # json_get <python-expression on d>  (reads JSON on stdin)
  if command -v python3 >/dev/null 2>&1; then
    python3 -c "import sys,json; d=json.load(sys.stdin); print($1)"
  else
    die "python3 is required for this step (try: sudo apt install python3)"
  fi
}

# Make sure API_TOKEN is saved, reading it from the app log if needed. The
# installer prints it once, the first time the database is set up.
ensure_token() {
  [ -n "$(getenv API_TOKEN)" ] && return 0
  local tok
  tok=$(compose logs app 2>&1 | grep -o 'LISTMONK_ADMIN_API_TOKEN="[^"]*"' | tail -1 | cut -d'"' -f2 || true)
  [ -n "$tok" ] || return 1
  setenv API_TOKEN "$tok"
}

cmd_up() {
  local image="${1:-}"
  [ -n "$image" ] || die "usage: ./resend-test.sh up <dockerhub-user>/listmonk:sha-xxxxxxx"
  need docker; need curl
  docker compose version >/dev/null 2>&1 || die "'docker compose' (v2) is required"

  [ -n "$(getenv DB_PASSWORD)" ]    || setenv DB_PASSWORD "$(rand)"
  [ -n "$(getenv ADMIN_USER)" ]     || setenv ADMIN_USER admin
  [ -n "$(getenv ADMIN_PASSWORD)" ] || setenv ADMIN_PASSWORD "$(rand)"
  [ -n "$(getenv API_USER)" ]       || setenv API_USER apitest
  setenv LISTMONK_IMAGE "$image"

  info "Pulling $image (this must be an ARM64 image on an ARM64 VPS)"
  compose pull
  info "Starting the test stack on 127.0.0.1:$PORT"
  compose up -d
  wait_for 180 "listmonk to become healthy" healthy

  ensure_token || die "could not find the API token in the logs. Run './resend-test.sh down' then 'up' again for a clean start."

  cat <<MSG

Test stack is up. Nothing is exposed to the internet.

  Next step:  ./resend-test.sh send you@example.com
  Web UI:     from your own computer run   ssh -L ${PORT}:127.0.0.1:${PORT} <user>@<your-vps>
              then open http://localhost:${PORT}/admin
              login: $(getenv ADMIN_USER) / $(getenv ADMIN_PASSWORD)
MSG
}

cmd_send() {
  local to="${1:-}" from="${2:-Resend Test <onboarding@resend.dev>}"
  [ -n "$to" ] || die "usage: ./resend-test.sh send <your-email> [from-address]"
  [[ "$to" =~ ^[^[:space:]@\"\\]+@[^[:space:]@\"\\]+\.[^[:space:]@\"\\]+$ ]] || die "'$to' doesn't look like an email address"
  [[ "$from" != *'"'* && "$from" != *'\'* ]] || die "the from address must not contain quotes or backslashes"
  need curl
  [ -f "$ENV_FILE" ] || die "no test stack yet. Run './resend-test.sh up <image>' first."
  healthy >/dev/null || die "listmonk isn't answering on $BASE yet. Wait a minute and retry, or check: ./resend-test.sh logs"
  ensure_token || die "couldn't find the API token. Run './resend-test.sh down' then './resend-test.sh up <image>' for a clean start."

  local key="${RESEND_API_KEY:-}"
  if [ -z "$key" ]; then read -r -s -p "Resend API key (typing is hidden): " key; echo; fi
  [[ "$key" =~ ^re_[A-Za-z0-9_-]{8,}$ ]] || die "that doesn't look like a Resend API key (they start with re_)"

  info "Registering the Resend sender as '$MESSENGER' (the app restarts itself)"
  api PUT /api/settings/resend \
    "[{\"name\":\"$MESSENGER\",\"enabled\":true,\"api_key\":\"$key\",\"root_url\":\"\",\"max_conns\":10,\"timeout\":\"10s\",\"max_msg_retries\":3,\"rate_limit\":2}]" >/dev/null

  info "Waiting for the app to restart with the new sender"
  sleep 2
  wait_for 90 "the '$MESSENGER' sender to load" bash -c "curl -fsS --max-time 3 -H 'Authorization: token $(getenv API_USER):$(getenv API_TOKEN)' '$BASE/api/config' | grep -q '\"$MESSENGER\"'"
  echo "    OK: the Resend sender loaded successfully."

  info "Finding the transactional template"
  local tpl
  tpl=$(api GET /api/templates | json_get '[t["id"] for t in d["data"] if t["type"]=="tx"][0]' 2>/dev/null || true)
  [[ "$tpl" =~ ^[0-9]+$ ]] || die "could not find a transactional template in the test stack"

  info "Sending a test e-mail to $to"
  local since; since=$(date -u +%Y-%m-%dT%H:%M:%SZ)
  api POST /api/tx \
    "{\"subscriber_emails\":[\"$to\"],\"subscriber_mode\":\"external\",\"template_id\":$tpl,\"messenger\":\"$MESSENGER\",\"from_email\":\"$from\",\"subject\":\"listmonk + Resend test\",\"content_type\":\"html\",\"data\":{}}" >/dev/null
  echo "    Queued. Waiting a few seconds for delivery to Resend..."
  sleep 8

  local errs
  errs=$(compose logs --since "$since" app 2>&1 | grep -iE 'error sending message|resend:' || true)
  if [ -n "$errs" ]; then
    echo; echo "FAIL: errors were logged while sending:"; echo "$errs"
    echo; echo "Common causes: wrong API key, or the From domain isn't verified in Resend."
    echo "With the default onboarding@resend.dev From address you can only send to the e-mail your Resend account was created with."
    exit 1
  fi
  echo
  echo "PASS (no send errors logged). Now confirm:"
  echo "  1. The e-mail arrived at $to (check spam too)."
  echo "  2. It appears under Emails at https://resend.com/emails with status Delivered."
}

cmd_logs() { compose logs -f --tail 100 app; }

cmd_down() {
  [ -f "$ENV_FILE" ] || { echo "Nothing to remove."; return; }
  need docker
  compose down -v
  rm -f "$ENV_FILE"
  echo "Test stack and its database removed. Your real listmonk was not touched."
}

case "${1:-}" in
  up)   shift; cmd_up "$@" ;;
  send) shift; cmd_send "$@" ;;
  logs) cmd_logs ;;
  down) cmd_down ;;
  *)    sed -n '2,9p' "$0" | sed 's/^# \{0,1\}//'; exit 1 ;;
esac
