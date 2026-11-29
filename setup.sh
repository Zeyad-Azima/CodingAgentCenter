#!/bin/sh
# CodingAgentCenter: set up .env and run the server in Docker.
#
#   ./setup.sh            interactive setup (writes .env), then build and start
#   ./setup.sh start      build (if needed) and start with the existing .env
#   ./setup.sh stop       stop the server (backups are kept in the volume)
#   ./setup.sh restart    restart the server
#   ./setup.sh update     rebuild the image and restart
#   ./setup.sh logs       follow the server logs
#   ./setup.sh status     show whether it's running and the dashboard URL
#   ./setup.sh network    change which interfaces it listens on and its addresses
#   ./setup.sh reset-2fa  turn off two-factor sign-in (lost phone) and sign out all browsers
#
# Works with Docker or Podman, on Linux and macOS.
set -eu

cd "$(dirname "$0")"
ENV_FILE=.env

# ---------- output helpers ----------
if [ -t 1 ]; then
  B=$(printf '\033[1m'); D=$(printf '\033[2m'); G=$(printf '\033[32m')
  Y=$(printf '\033[33m'); R=$(printf '\033[31m'); V=$(printf '\033[35m'); N=$(printf '\033[0m')
else B= D= G= Y= R= V= N=; fi
say()  { printf '%s\n' "$*"; }
step() { printf '\n%s==>%s %s%s%s\n' "$V" "$N" "$B" "$*" "$N"; }
ok()   { printf '  %s✓%s %s\n' "$G" "$N" "$*"; }
warn() { printf '  %s!%s %s\n' "$Y" "$N" "$*"; }
die()  { printf '%serror:%s %s\n' "$R" "$N" "$*" >&2; exit 1; }

ask() { # ask "Question" "default" -> sets REPLY
  if [ -n "${2:-}" ]; then printf '%s %s[%s]%s: ' "$1" "$D" "$2" "$N"; else printf '%s: ' "$1"; fi
  read -r REPLY || REPLY=
  [ -n "$REPLY" ] || REPLY=${2:-}
}
yesno() { # yesno "Question" y|n
  ask "$1 (y/n)" "$2"
  case $REPLY in [Yy]*) return 0 ;; *) return 1 ;; esac
}

# ---------- container tooling ----------
find_compose() {
  if docker compose version >/dev/null 2>&1; then COMPOSE="docker compose"
  elif command -v docker-compose >/dev/null 2>&1; then COMPOSE="docker-compose"
  elif podman compose version >/dev/null 2>&1; then COMPOSE="podman compose"
  elif command -v podman-compose >/dev/null 2>&1; then COMPOSE="podman-compose"
  else die "Docker Compose not found. Install Docker (with the compose plugin) or Podman + podman-compose."
  fi
}
compose() { $COMPOSE --env-file "$ENV_FILE" "$@"; }

# ---------- reading .env ----------
env_get() { # env_get KEY -> value without surrounding quotes
  [ -f "$ENV_FILE" ] || return 0
  sed -n "s/^$1=//p" "$ENV_FILE" | tail -n 1 | sed "s/^'\(.*\)'\$/\1/; s/^\"\(.*\)\"\$/\1/"
}

env_set() { # env_set KEY VALUE: replace or append in .env
  tmp="$ENV_FILE.tmp.$$"
  awk -v k="$1" -v v="$2" 'BEGIN{d=0} index($0, k "=")==1 {print k "=" v; d=1; next} {print} END{if(!d) print k "=" v}' "$ENV_FILE" >"$tmp"
  chmod 600 "$tmp"; mv "$tmp" "$ENV_FILE"
}

# ---------- address detection ----------
lan_ips() {
  if command -v ip >/dev/null 2>&1; then
    ip -4 -o addr show scope global 2>/dev/null |
      awk '$2 !~ /^(docker|podman|br-|veth|virbr|cni|flannel|tailscale|tun|wg)/ {split($4,a,"/"); print a[1]}'
  elif command -v ifconfig >/dev/null 2>&1; then
    ifconfig 2>/dev/null | awk '/^[a-z]/{i=$1} /inet /{ if (i !~ /^(lo|utun|bridge|docker|vmnet)/ && $2 != "127.0.0.1") print $2 }'
  fi
}
tailscale_ip() {
  if command -v tailscale >/dev/null 2>&1; then
    tailscale ip -4 2>/dev/null | head -n 1
  elif command -v ip >/dev/null 2>&1; then
    ip -4 -o addr show dev tailscale0 2>/dev/null | awk '{split($4,a,"/"); print a[1]}' | head -n 1
  fi
}
tailscale_name() {
  command -v tailscale >/dev/null 2>&1 || return 0
  tailscale status --json 2>/dev/null | sed -n 's/.*"DNSName": *"\([^"]*\)\.".*/\1/p' | head -n 1
}

host_name() { hostname 2>/dev/null | cut -d. -f1; }

# choose_network PORT -> sets BIND, URL (main address) and URLS (the others)
choose_network() {
  port=$1
  TS=$(tailscale_ip || true); TSN=$(tailscale_name || true)
  IPS=$(lan_ips || true)
  say ""
  say "  ${B}Which network interfaces should the dashboard listen on?${N}"
  say "    ${B}1)${N} All interfaces          ${D}reachable at every address of this machine (recommended)${N}"
  say "    ${B}2)${N} One address only        ${D}e.g. just Tailscale, not the local network${N}"
  say "    ${B}3)${N} This machine only       ${D}127.0.0.1, for a reverse proxy or Tailscale Serve in front${N}"
  case $(env_get CAC_BIND) in ''|0.0.0.0) d=1 ;; 127.0.0.1) d=3 ;; *) d=2 ;; esac
  ask "  Choose" "$d"
  case $REPLY in
    1) BIND=0.0.0.0 ;;
    2)
      i=0; LIST=""
      for ip in $TS $IPS; do i=$((i+1)); LIST="$LIST$i|$ip
"; done
      [ $i -gt 0 ] || die "no network addresses found; choose 1 or 3"
      printf '%s' "$LIST" | while IFS='|' read -r n ip; do
        printf '    %s%s)%s %-18s %s%s%s\n' "$B" "$n" "$N" "$ip" "$D" "$([ "$ip" = "$TS" ] && echo Tailscale || echo 'Local network')" "$N"
      done
      ask "  Listen on" 1
      BIND=$(printf '%s' "$LIST" | awk -F'|' -v n="$REPLY" '$1==n {print $2}')
      [ -n "$BIND" ] || die "invalid choice: $REPLY" ;;
    3) BIND=127.0.0.1 ;;
    *) die "invalid choice: $REPLY" ;;
  esac

  # Every address this choice answers on, best first.
  CANDS=""
  add() { CANDS="$CANDS$1|$2
"; }
  if [ "$BIND" = 0.0.0.0 ] || [ "$BIND" = "$TS" ]; then
    [ -n "$TSN" ] && add "http://$TSN:$port" "Tailscale name (anywhere on your tailnet)"
    [ -n "$TS" ] && add "http://$TS:$port" "Tailscale IP (anywhere on your tailnet)"
  fi
  if [ "$BIND" = 0.0.0.0 ]; then
    for ip in $IPS; do add "http://$ip:$port" "Local network (same Wi-Fi/LAN only)"; done
    hn=$(host_name); [ -n "$hn" ] && add "http://$hn.local:$port" "Hostname (if your network resolves .local names)"
  elif [ "$BIND" != 127.0.0.1 ] && [ "$BIND" != "$TS" ]; then
    add "http://$BIND:$port" "Local network (same Wi-Fi/LAN only)"
  fi
  if [ "$BIND" = 0.0.0.0 ] || [ "$BIND" = 127.0.0.1 ]; then
    add "http://127.0.0.1:$port" "This machine only (an agent on the server itself)"
  fi

  say ""
  say "  ${B}Addresses for your other machines${N}"
  say "  ${D}The install command includes all of them and uses the first one each machine can reach.${N}"
  say "  ${D}Agents remember them too, and switch to another if the one they use stops answering.${N}"
  say "  ${D}Which should be tried first?${N}"
  i=0; CHOICES=""
  OLDIFS=$IFS; IFS='
'
  for c in $CANDS; do i=$((i+1)); CHOICES="$CHOICES$i|$c
"; done
  IFS=$OLDIFS
  i=$((i+1)); CHOICES="$CHOICES$i|custom|Add my own address or hostname (e.g. a reverse proxy), tried first
"
  printf '%s' "$CHOICES" | while IFS='|' read -r n url label; do
    if [ "$url" = custom ]; then printf '    %s%s)%s %s\n' "$B" "$n" "$N" "$label"
    else printf '    %s%s)%s %-40s %s%s%s\n' "$B" "$n" "$N" "$url" "$D" "$label" "$N"; fi
  done
  d=1; old=$(env_get CAC_PUBLIC_URL)
  [ -n "$old" ] && d=$(printf '%s' "$CHOICES" | awk -F'|' -v u="$old" '$2==u {print $1}' | head -n 1) && [ -n "$d" ] || d=1
  ask "  Choose" "$d"
  URL=$(printf '%s' "$CHOICES" | awk -F'|' -v n="$REPLY" '$1==n {print $2}')
  [ -n "$URL" ] || die "invalid choice: $REPLY"
  if [ "$URL" = custom ]; then
    ask "  Address (e.g. https://cac.example.com or http://myserver:$port)" ""
    URL=$REPLY
    case $URL in http://*|https://*) ;; *) URL="http://$URL" ;; esac
    URL=${URL%/}
    # Add the port unless it's https (a proxy) or already has one.
    case $URL in https://*) ;; *) case ${URL#*://} in *:*) ;; *) URL="$URL:$port" ;; esac ;; esac
  fi
  URLS=$(printf '%s' "$CANDS" | cut -d'|' -f1 | grep -vxF "$URL" | paste -s -d, - || true)
  if [ "$BIND" = 127.0.0.1 ] && [ "${URL#http://127.0.0.1}" != "$URL" ]; then
    warn "Other machines can't reach 127.0.0.1. Put a reverse proxy or Tailscale Serve in front, and re-run ./setup.sh network with its address."
  fi
}

gen_password() {
  LC_ALL=C tr -dc 'A-Za-z0-9' </dev/urandom 2>/dev/null | head -c 24
}

# ---------- interactive setup ----------
setup_env() {
  step "Configure"

  if [ -f "$ENV_FILE" ]; then
    say "  An existing $ENV_FILE was found:"
    say "    ${D}CAC_USERNAME=$(env_get CAC_USERNAME)${N}"
    say "    ${D}CAC_PUBLIC_URL=$(env_get CAC_PUBLIC_URL)${N}"
    say "    ${D}CAC_PORT=$(env_get CAC_PORT)${N}"
    say "    ${D}CAC_BIND=$(env_get CAC_BIND | grep . || echo '0.0.0.0 (all interfaces)')${N}"
    if ! yesno "  Reconfigure it?" n; then ok "Keeping $ENV_FILE"; return; fi
  fi

  # Port
  ask "  Port for the dashboard" "$(env_get CAC_PORT | grep . || echo 8420)"
  PORT=$REPLY
  case $PORT in ''|*[!0-9]*) die "port must be a number" ;; esac

  choose_network "$PORT"

  # Username
  say ""
  say "  ${B}Dashboard login${N}"
  while :; do
    ask "  Username" "$(env_get CAC_USERNAME | grep . || echo admin)"
    USERNAME=$REPLY
    case $USERNAME in
      *[!A-Za-z0-9._@-]*|'') warn "Use letters, numbers and . _ @ - only." ;;
      *) break ;;
    esac
  done

  # Password
  if yesno "  Generate a strong random password?" y; then
    PASS=$(gen_password)
    [ ${#PASS} -ge 16 ] || die "could not generate a password"
    SHOW_PASS=1
  else
    while :; do
      printf '  Password (hidden): '; stty -echo 2>/dev/null || true; read -r PASS || PASS=; stty echo 2>/dev/null || true; printf '\n'
      printf '  Again: ';             stty -echo 2>/dev/null || true; read -r PASS2 || PASS2=; stty echo 2>/dev/null || true; printf '\n'
      if [ "$PASS" != "$PASS2" ]; then warn "Passwords don't match, try again."; continue; fi
      if [ ${#PASS} -lt 8 ]; then warn "Use at least 8 characters."; continue; fi
      case $PASS in *"'"*) warn "Single quotes aren't allowed in the password."; continue ;; esac
      break
    done
    SHOW_PASS=0
  fi

  OFFSITE_DIR=$(env_get CAC_OFFSITE_DIR)
  if [ -f "$ENV_FILE" ]; then cp "$ENV_FILE" "$ENV_FILE.bak"; ok "Old settings saved to $ENV_FILE.bak"; fi
  umask 077
  cat >"$ENV_FILE" <<EOF
# Written by setup.sh on $(date '+%Y-%m-%d %H:%M'). Re-run ./setup.sh to change.
# Dashboard login. Turn on two-factor sign-in in Settings → Security.
CAC_USERNAME=$USERNAME
CAC_PASSWORD='$PASS'
# Main address your machines use to reach the server (install commands).
CAC_PUBLIC_URL=$URL
# Other addresses it answers on; offered as choices when adding a device.
CAC_PUBLIC_URLS=$URLS
# Port the dashboard listens on (host side).
CAC_PORT=$PORT
# Host interface to listen on: 0.0.0.0 = all, 127.0.0.1 = this machine only,
# or one address. Change with ./setup.sh network.
CAC_BIND=$BIND
# Optional: a NAS mount or USB drive for off-site copies to a folder
# (must be writable by uid 65532), e.g. CAC_OFFSITE_DIR=/mnt/backup-drive/cac
CAC_OFFSITE_DIR=$OFFSITE_DIR
EOF
  chmod 600 "$ENV_FILE"
  ok "Wrote $ENV_FILE (readable only by you)"
  if [ "$SHOW_PASS" = 1 ]; then
    say ""
    say "  Username: ${B}$USERNAME${N}"
    say "  Password: ${B}$PASS${N}"
    say "  ${D}Save it in your password manager. It's also in $ENV_FILE.${N}"
  fi
}

# ---------- run ----------
probe_host() { b=$(env_get CAC_BIND); case $b in ''|0.0.0.0) echo 127.0.0.1 ;; *) echo "$b" ;; esac; }

wait_ready() {
  port=$(env_get CAC_PORT); port=${port:-8420}
  printf '  Waiting for the server'
  n=0
  while [ $n -lt 60 ]; do
    if curl -fsS -o /dev/null "http://$(probe_host):$port/api/auth" 2>/dev/null; then printf '\n'; return 0; fi
    printf '.'; sleep 1; n=$((n+1))
  done
  printf '\n'; return 1
}

start() {
  [ -f "$ENV_FILE" ] || die "no $ENV_FILE yet. Run ./setup.sh first."
  step "Build and start"
  say "  ${D}The first build downloads the pinned base images and takes a few minutes.${N}"
  compose up -d --build
  if wait_ready; then ok "Server is up"; else
    warn "Server didn't answer within 60s. Check: ./setup.sh logs"; exit 1; fi
  summary
}

summary() {
  port=$(env_get CAC_PORT); port=${port:-8420}
  url=$(env_get CAC_PUBLIC_URL); bind=$(env_get CAC_BIND)
  say ""
  case $bind in
    ''|0.0.0.0) say "  ${B}Listening${N}   on all interfaces, port $port" ;;
    127.0.0.1)  say "  ${B}Listening${N}   on this machine only (127.0.0.1:$port)" ;;
    *)          say "  ${B}Listening${N}   on $bind:$port only" ;;
  esac
  say "  ${B}Dashboard${N}   $url"
  for u in $(env_get CAC_PUBLIC_URLS | tr ',' ' '); do say "              ${D}$u${N}"; done
  say "  ${B}Add a device${N} Dashboard → Devices → Add device, then run the one-liner; it tries each address above."
  say "              ${D}Re-running it on a machine that has the agent updates it in place.${N}"
  say "  ${B}Sign in${N}     as $(env_get CAC_USERNAME), then turn on two-factor sign-in in Settings → Security."
  say "  ${B}Manage${N}      ./setup.sh stop | restart | update | logs | status | network | reset-2fa"
}

status() {
  compose ps
  port=$(env_get CAC_PORT); port=${port:-8420}
  if curl -fsS -o /dev/null "http://$(probe_host):$port/api/auth" 2>/dev/null; then ok "Responding on port $port"; summary
  else warn "Not responding on port $port"; fi
}

check_tools() {
  command -v curl >/dev/null 2>&1 || die "curl is required"
  find_compose
}

case ${1:-setup} in
  setup)   say "${B}CodingAgentCenter setup${N}"; check_tools; ok "Using: $COMPOSE"; setup_env; start ;;
  start)   check_tools; start ;;
  stop)    check_tools; compose down; ok "Stopped. Your backups are kept." ;;
  restart) check_tools; compose restart; wait_ready && ok "Restarted"; summary ;;
  update)  check_tools; start ;;
  network)
    check_tools
    [ -f "$ENV_FILE" ] || die "no $ENV_FILE yet. Run ./setup.sh first."
    port=$(env_get CAC_PORT); port=${port:-8420}
    choose_network "$port"
    cp "$ENV_FILE" "$ENV_FILE.bak"
    env_set CAC_BIND "$BIND"; env_set CAC_PUBLIC_URL "$URL"; env_set CAC_PUBLIC_URLS "$URLS"
    ok "Saved (old settings in $ENV_FILE.bak)"
    # The port binding changes, so the container is recreated, not restarted.
    compose up -d
    if wait_ready; then ok "Server is up"; summary; else warn "Server didn't answer within 60s. Check: ./setup.sh logs"; exit 1; fi ;;
  logs)    check_tools; compose logs -f --tail 100 ;;
  status)  check_tools; status ;;
  reset-2fa)
    check_tools
    yesno "Turn off two-factor sign-in and sign out every browser?" n || exit 0
    compose exec cac /app/cac-server reset-2fa ;;
  -h|--help|help) sed -n '2,14p' "$0" | sed 's/^# \{0,1\}//' ;;
  *) die "unknown command: $1 (try ./setup.sh help)" ;;
esac
