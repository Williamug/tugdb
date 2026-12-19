#!/usr/bin/env bash
# TugDB test lab helper. Run from the repository root via make (see tests/lab/README.md).
set -euo pipefail

LAB="$(cd "$(dirname "$0")/.." && pwd)"
SECRETS="$LAB/.secrets"
COMPOSE=(docker compose -f "$LAB/compose.yml")
SSH=(ssh -i "$SECRETS/id_ed25519" -p 2222 -o UserKnownHostsFile="$SECRETS/known_hosts" -o StrictHostKeyChecking=yes -o LogLevel=ERROR deploy@127.0.0.1)

say() { printf '\n\033[1;36m▶ %s\033[0m\n' "$*"; }

up() {
  mkdir -p "$SECRETS"
  chmod 700 "$SECRETS"
  if [ ! -f "$SECRETS/id_ed25519" ]; then
    say "Generating the lab SSH key (tests/lab/.secrets, git-ignored)"
    ssh-keygen -q -t ed25519 -N "" -C "tugdb-lab" -f "$SECRETS/id_ed25519"
  fi
  say "Starting containers (first run builds the VPS image and pulls ~2 GB)"
  "${COMPOSE[@]}" up -d --build --wait
  say "Recording the VPS host key in the lab known_hosts (not your ~/.ssh)"
  for _ in $(seq 1 20); do
    if ssh-keyscan -p 2222 -t ed25519 127.0.0.1 >"$SECRETS/known_hosts" 2>/dev/null && [ -s "$SECRETS/known_hosts" ]; then break; fi
    sleep 1
  done
  "${SSH[@]}" 'echo "VPS reachable over SSH as $(whoami); $(mydumper --version | head -1)"'
}

seed() {
  local scale="${1:-1}"
  say "Seeding hostile data on the cPanel source (scale $scale)"
  go run ./tests/lab/cmd/seed --dsn 'root:root-pass@tcp(127.0.0.1:13306)/' --schema acct_shop --scale "$scale" --definer "'acct_olddev'@'localhost'"
  say "Seeding hostile data on the VPS MySQL 8.0 source (scale $scale)"
  go run ./tests/lab/cmd/seed --dsn 'root:root-pass@tcp(127.0.0.1:13307)/' --schema shop --scale "$scale" --definer "'acct_olddev'@'localhost'"
}

# baseline runs the "20-line script" migration (ADR 0001) on the VPS: what an
# experienced developer would do by hand today. TugDB must beat this.
baseline() {
  local dst="${1:-dst-mariadb}" via="${2:-src-cpanel}" extra="${3:-}"
  say "Baseline script migration: cPanel acct_shop → $dst (via $via), run on the VPS"
  "${SSH[@]}" "bash -s -- $(printf "%q " "$dst" "$via" "$extra")" <<'REMOTE'
set -uo pipefail
dst="$1"; via="$2"; extra="$3"
dir=/staging/baseline
rm -rf "$dir"
echo "\$ mydumper --host $via --user acct_user --database acct_shop --outputdir $dir --threads 4 --rows 10000 --compress ZSTD $extra"
# shellcheck disable=SC2086
mydumper --host "$via" --user acct_user --password cpanel-pass --database acct_shop \
  --outputdir "$dir" --threads 4 --rows 10000 --compress ZSTD $extra --verbose 2 2>&1 | tail -n 15
dump=$?
echo "mydumper exit code: $dump"
if [ "$dump" -ne 0 ]; then
  # mydumper also exits 1 on warnings (e.g. no binlog privilege) with a usable dump.
  # A typical script carries on if files exist; so do we, to see what happens next.
  [ -f "$dir/metadata" ] || exit "$dump"
  echo "(dump files exist; continuing like a script using ';' instead of '&&')"
fi
echo
echo "\$ myloader --host $dst --user restorer --directory $dir --drop-table --threads 4"
myloader --host "$dst" --user restorer --password restorer-pass --directory "$dir" \
  --drop-table --threads 4 --verbose 2 2>&1 | tail -n 15
load=$?
echo "myloader exit code: $load"
exit "$load"
REMOTE
}

oracle() {
  local dst_port="${1:-13309}"
  say "Independent oracle: cPanel source vs destination on port $dst_port"
  go run ./tests/lab/cmd/oracle \
    --a 'root:root-pass@tcp(127.0.0.1:13306)/acct_shop' \
    --b "root:root-pass@tcp(127.0.0.1:${dst_port})/acct_shop"
}

chaos() {
  case "${1:-}" in
    cut)     curl -fsS -XPOST localhost:8474/proxies/src_cpanel -d '{"enabled":false}' >/dev/null && echo "Network to cPanel source: CUT" ;;
    restore) curl -fsS -XPOST localhost:8474/proxies/src_cpanel -d '{"enabled":true}' >/dev/null && echo "Network to cPanel source: restored" ;;
    slow)    curl -fsS -XPOST localhost:8474/proxies/src_cpanel/toxics -d '{"name":"slow","type":"bandwidth","attributes":{"rate":512}}' >/dev/null && echo "Network to cPanel source: 512 KB/s" ;;
    fast)    curl -fsS -XDELETE localhost:8474/proxies/src_cpanel/toxics/slow >/dev/null && echo "Network to cPanel source: full speed" ;;
    *) echo "usage: lab.sh chaos cut|restore|slow|fast"; exit 2 ;;
  esac
}

shell() { "${SSH[@]}"; }

down() { "${COMPOSE[@]}" down -v; }

# tug runs the TugDB CLI against the lab with an isolated home and the lab's SSH trust.
tug() {
  export TUGDB_HOME="$LAB/.secrets/tug-home"
  export TUGDB_SSH_KNOWN_HOSTS="$SECRETS/known_hosts"
  "$(pwd)/bin/tug" "$@"
}

"$@"
