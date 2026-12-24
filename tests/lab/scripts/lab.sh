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
  # shellcheck disable=SC2016 # expanded on the VPS, not here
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

# sql runs a query as root on a lab server, in acct_shop (shop on the MySQL
# 8.0 source), e.g.
#   lab.sh sql dst-mariadb "SELECT COUNT(*) FROM orders"
# Without a query it opens an interactive client.
sql() {
  local server="${1:?usage: lab.sh sql src-cpanel|src-mysql|dst-mariadb|dst-mysql [query]}" client=mariadb db=acct_shop
  shift
  case "$server" in dst-mysql) client=mysql ;; src-mysql) client=mysql db=shop ;; esac
  # The password goes in MYSQL_PWD, so the client doesn't warn about it.
  if [ $# -eq 0 ]; then
    "${COMPOSE[@]}" exec -e MYSQL_PWD=root-pass "$server" "$client" --default-character-set=utf8mb4 -uroot "$db"
  else
    "${COMPOSE[@]}" exec -T -e MYSQL_PWD=root-pass "$server" "$client" --default-character-set=utf8mb4 -uroot --table "$db" -e "$*"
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
  export TUGDB_MYSQL8_APP_PASSWORD=app-pass TUGDB_OLD_MARIADB_PASSWORD=app-pass
  "$(pwd)/bin/tug" "$@"
}

# connect registers the lab connections that are not registered yet. If they
# point at another copy of this folder (it was moved or renamed), they are
# registered again; the lab's migration history stays.
connect() {
  local key="$SECRETS/id_ed25519" via=(--ssh-host 127.0.0.1 --ssh-port 2222 --ssh-user deploy)
  local have
  have="$(tug connection list 2>/dev/null | awk 'NR>1 {print $1}')"
  say "Registering the lab connections (all reached through the VPS over SSH)"
  if [ -n "$have" ] && ! tug connection list --json | grep -qF "\"$(cd "$SECRETS" && pwd)/id_ed25519\""; then
    echo "The registered ones use a key in another folder; replacing them."
    local n
    for n in $have; do tug connection remove "$n" --force; done
    have=""
  fi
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
  # The try-it step 11 destination, if it was set up.
  "${COMPOSE[@]}" exec -T src-cpanel mariadb -uroot -proot-pass -e "DROP DATABASE IF EXISTS app8" 2>/dev/null
}

# mysql8-app sets up try-it step 11 (F28): an app on MySQL 8.0 whose
# database uses MySQL 8's default collation, utf8mb4_0900_ai_ci, to be moved
# to an older MariaDB (the 10.6 server, which lacks that collation). Both
# servers get an app_user that owns the app8 database; the connections
# mysql8-app and old-mariadb are registered.
mysql8-app() {
  say "Creating the app8 database on MySQL 8.0, in utf8mb4_0900_ai_ci (MySQL 8's default)"
  "${COMPOSE[@]}" exec -T -e MYSQL_PWD=root-pass src-mysql mysql -uroot -e "
    DROP DATABASE IF EXISTS app8;
    CREATE DATABASE app8 DEFAULT CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci;
    CREATE USER IF NOT EXISTS 'app_user'@'%' IDENTIFIED BY 'app-pass';
    GRANT ALL ON app8.* TO 'app_user'@'%';" 2>/dev/null
  # Created as app_user, so the view and trigger are owned by an account
  # that exists on the destination too.
  "${COMPOSE[@]}" exec -T -e MYSQL_PWD=app-pass src-mysql mysql -uapp_user -h127.0.0.1 app8 2>/dev/null <<'SQL'
SET NAMES utf8mb4;
CREATE TABLE tags (
  id INT PRIMARY KEY,
  name VARCHAR(40) NOT NULL,
  code VARCHAR(20) COLLATE utf8mb4_0900_bin,
  UNIQUE KEY name (name)
);
-- 'a' and 'a ' are different values here: MySQL 8's collations count trailing spaces.
INSERT INTO tags VALUES (1,'a','x'),(2,'a ','X'),(3,'café','y'),(4,'Straße','Y'),(5,'Київ','z'),(6,'😀','Z'),(7,'İstanbul',NULL);
CREATE TABLE notes (id INT PRIMARY KEY AUTO_INCREMENT, tag_id INT, body TEXT, FOREIGN KEY (tag_id) REFERENCES tags(id));
INSERT INTO notes (tag_id, body) VALUES (1,'first'),(3,'naïve résumé'),(5,'Ї і');
CREATE VIEW cafe_tags AS SELECT name FROM tags WHERE name LIKE 'caf%';
SQL
  # With binary logging on, MySQL 8.0 lets only SUPER create triggers: root
  # creates it on app_user's behalf.
  "${COMPOSE[@]}" exec -T -e MYSQL_PWD=root-pass src-mysql mysql -uroot app8 -e "
    CREATE DEFINER='app_user'@'%' TRIGGER notes_trim BEFORE INSERT ON notes FOR EACH ROW SET NEW.body = TRIM(NEW.body);" 2>/dev/null
  say "Giving app_user the same rights on the old MariaDB 10.6 server"
  "${COMPOSE[@]}" exec -T src-cpanel mariadb -uroot -proot-pass -e "
    DROP DATABASE IF EXISTS app8;
    CREATE USER IF NOT EXISTS 'app_user'@'%' IDENTIFIED BY 'app-pass';
    GRANT ALL ON app8.* TO 'app_user'@'%';"
  local key="$SECRETS/id_ed25519" via=(--ssh-host 127.0.0.1 --ssh-port 2222 --ssh-user deploy) have
  have="$(tug connection list 2>/dev/null | awk 'NR>1 {print $1}')"
  say "Registering the connections mysql8-app and old-mariadb"
  for c in "mysql8-app src-mysql" "old-mariadb src-cpanel"; do
    # shellcheck disable=SC2086 # split the entry into its fields
    set -- $c
    if grep -qx "$1" <<<"$have"; then echo "Connection \"$1\" already registered."; continue; fi
    tug connection add "$1" --host "$2" --database app8 --user app_user "${via[@]}" --ssh-key "$key"
  done
}

# crash-runner simulates the server going down in the middle of a restore
# (F12): it waits until the newest migration on the VPS is restoring, lets it
# work for a moment (default 0.3 s), then kills the runner and MyLoader at
# once with kill -9, as a power cut or an out-of-memory kill would.
crash-runner() {
  local after="${1:-0.3}"
  say "Waiting for the newest migration to start its restore, then crashing it after ${after}s"
  "${SSH[@]}" "bash -s -- $after" <<'REMOTE'
set -u
after="$1"
d=$(ls -td ~/.tugdb/runs/*/ | head -1); d=${d%/}
started=""
for _ in $(seq 1 1200); do
  st=$(tr -d ' \n' < "$d/state.json" 2>/dev/null)
  if grep -q '"name":"restore","status":"running"' <<<"$st"; then started=1; break; fi
  # The lab's migration takes about two seconds: if it already ended, say so.
  if grep -qE '^\{"id":"[^"]*","status":"(completed|failed)"' <<<"$st"; then
    echo "$(basename "$d") already finished before its restore could be interrupted; nothing killed."
    echo "Start the migration and the crash on one line, e.g.:"
    echo "  tests/lab/scripts/lab.sh tug migrate cpanel vps-mariadb --definers reown --overwrite --yes --detach && tests/lab/scripts/lab.sh crash-runner"
    exit 1
  fi
  sleep 0.05
done
if [ -z "$started" ]; then echo "$(basename "$d") did not reach its restore within a minute; nothing killed"; exit 1; fi
sleep "$after"
pid=$(tr -d ' \n' < "$d/state.json" | grep -o '"pid":[0-9]*' | head -1 | cut -d: -f2)
kill -9 "$pid" 2>/dev/null && echo "runner (pid $pid) killed"
pkill -9 -f -- "--directory $d/dump" && echo "myloader killed"
echo "$(basename "$d") interrupted in the middle of its restore"
REMOTE
}

# busy-source makes the cPanel source busy, like a shop at its peak, for
# throttling (F16): `sessions` queries running at once for `seconds`. They run
# inside the database container, like the website's own, so TugDB counts them
# as the source's load. It returns at once; the load ends by itself.
busy-source() {
  local seconds="${1:-30}" sessions="${2:-40}"
  say "The cPanel source gets busy: $sessions queries running at once for ${seconds}s"
  "${COMPOSE[@]}" exec -d -T src-cpanel bash -c "for i in \$(seq $sessions); do mariadb -uroot -proot-pass -e 'SELECT SLEEP($seconds)' >/dev/null & done; wait"
  sleep 1
  "${COMPOSE[@]}" exec -T src-cpanel mariadb -uroot -proot-pass -N -e "SHOW GLOBAL STATUS LIKE 'Threads_running'" | awk '{print "Queries running on the source now: " $2}'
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
