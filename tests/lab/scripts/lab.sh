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

# sql runs a query as root in acct_shop on a lab server, e.g.
#   lab.sh sql dst-mariadb "SELECT COUNT(*) FROM orders"
# Without a query it opens an interactive client.
sql() {
  local server="${1:?usage: lab.sh sql src-cpanel|dst-mariadb|dst-mysql [query]}" client=mariadb
  shift
  case "$server" in dst-mysql|src-mysql) client=mysql ;; esac
  # The password goes in MYSQL_PWD, so the client doesn't warn about it.
  if [ $# -eq 0 ]; then
    "${COMPOSE[@]}" exec -e MYSQL_PWD=root-pass "$server" "$client" -uroot acct_shop
  else
    "${COMPOSE[@]}" exec -T -e MYSQL_PWD=root-pass "$server" "$client" -uroot --table acct_shop -e "$*"
  fi
}

down() { "${COMPOSE[@]}" down -v; }

# tug runs the TugDB CLI against the lab: isolated home, the lab's SSH trust
# and the lab passwords (the same settings as `source tests/lab/env.sh`).
tug() {
  export TUGDB_HOME="$LAB/.secrets/tug-home"
  export TUGDB_SSH_KNOWN_HOSTS="$SECRETS/known_hosts"
  export TUGDB_CPANEL_PASSWORD=cpanel-pass TUGDB_CPANEL_DIRECT_PASSWORD=cpanel-pass
  export TUGDB_VPS_MARIADB_PASSWORD=restorer-pass TUGDB_VPS_MYSQL_PASSWORD=restorer-pass
  "$(pwd)/bin/tug" "$@"
}

# connect registers the lab connections that are not registered yet. (A
# connection used by a recorded migration can't be removed, so existing ones
# are kept as they are.)
connect() {
  local key="$SECRETS/id_ed25519" via=(--ssh-host 127.0.0.1 --ssh-port 2222 --ssh-user deploy)
  local have
  have="$(tug connection list 2>/dev/null | awk 'NR>1 {print $1}')"
  say "Registering the lab connections (all reached through the VPS over SSH)"
  add() {
    if grep -qx "$1" <<<"$have"; then echo "Connection \"$1\" already registered."; return; fi
    tug connection add "$@" "${via[@]}" --ssh-key "$key"
  }
  add cpanel      --host src-cpanel  --database acct_shop --user acct_user
  add vps-mariadb --host dst-mariadb --database acct_shop --user restorer
  add vps-mysql   --host dst-mysql   --database acct_shop --user restorer
}

# reset puts the lab back to the story's start: routines unreadable to the
# migration user (failure F17) and empty destinations.
reset() {
  say "Resetting: cPanel user can't read routine code; destinations emptied; MySQL 8.4 packet limit back to 4 MB"
  "${COMPOSE[@]}" exec -T src-cpanel mariadb -uroot -proot-pass -e "REVOKE SELECT ON mysql.proc FROM 'acct_user'@'172.30.0.10'; REVOKE SELECT ON mysql.proc FROM 'acct_user'@'172.30.0.20';" 2>/dev/null || true
  "${COMPOSE[@]}" exec -T dst-mariadb mariadb -uroot -proot-pass -e "DROP DATABASE IF EXISTS acct_shop" 2>/dev/null
  "${COMPOSE[@]}" exec -T dst-mysql   mysql   -uroot -proot-pass -e "DROP DATABASE IF EXISTS acct_shop; SET GLOBAL max_allowed_packet = 4194304" 2>/dev/null
}

# fix-packet does what TugDB asks the VPS admin to do for F7: raise the MySQL
# 8.4 destination's max_allowed_packet (the lab sets it to 4 MB on purpose).
fix-packet() {
  say "VPS admin raises max_allowed_packet on the MySQL 8.4 destination to 1 GB"
  "${COMPOSE[@]}" exec -T dst-mysql mysql -uroot -proot-pass -e "SET GLOBAL max_allowed_packet = 1073741824" 2>/dev/null
}

# fix-routines does what `tug plan` asks the hosting provider to do for F17:
# let the migration user read routine definitions.
fix-routines() {
  say "Hosting provider grants acct_user read access to routine definitions"
  "${COMPOSE[@]}" exec -T src-cpanel mariadb -uroot -proot-pass -e "GRANT SELECT ON mysql.proc TO 'acct_user'@'172.30.0.10'; GRANT SELECT ON mysql.proc TO 'acct_user'@'172.30.0.20';"
}

"$@"
