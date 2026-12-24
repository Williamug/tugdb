#!/usr/bin/env bash
# A narrated walkthrough of the lab: what goes wrong when moving a cPanel
# database to a VPS, what `tug plan` predicts, and what the independent oracle
# shows. Run with:  make lab-demo        (PAUSE=1 make lab-demo  to step through)
set -uo pipefail
cd "$(dirname "$0")/../../.."

LAB=tests/lab/scripts/lab.sh
KEY="$PWD/tests/lab/.secrets/id_ed25519"
export TUGDB_CPANEL_PASSWORD=cpanel-pass TUGDB_CPANEL_DIRECT_PASSWORD=cpanel-pass TUGDB_VPS_MARIADB_PASSWORD=restorer-pass
SCRIPT_FLAGS="--sync-thread-lock-mode=NO_LOCK -G -R -E"

c()     { docker compose -f tests/lab/compose.yml exec -T "$@"; }
tug()   { $LAB tug "$@"; }
title() { printf '\n\033[1;33m━━━ %s ━━━\033[0m\n' "$*"; }
story() { printf '\033[0;37m%s\033[0m\n' "$*"; }
run()   { printf '\033[1;32m$ %s\033[0m\n' "$*"; }
pause() { if [ "${PAUSE:-0}" = 1 ]; then read -r -p $'\n[Enter] to continue… ' _; fi; }

title "Setting the scene"
story "You run a shop app on cPanel shared hosting (MariaDB 10.6) and are moving it to a VPS (MariaDB 11.4)."
story "The cPanel account has two database users. Years ago, 'acct_olddev' created a view, a trigger,"
story "a stored procedure and a function. You migrate as 'acct_user'."
story "Resetting the lab to that starting point…"
c src-cpanel mariadb -uroot -proot-pass -e "REVOKE SELECT ON mysql.proc FROM 'acct_user'@'172.30.0.10'; REVOKE SELECT ON mysql.proc FROM 'acct_user'@'172.30.0.20';" 2>/dev/null
c dst-mariadb mariadb -uroot -proot-pass -e "DROP DATABASE IF EXISTS acct_shop" 2>/dev/null
$LAB seed 1 >/dev/null 2>&1
for n in cpanel cpanel-direct vps-mariadb; do tug connection remove "$n" --force >/dev/null 2>&1; done
pause

title "1. Connect straight from your laptop"
story "cPanel's 'Remote MySQL' only allows listed IP addresses. Your laptop isn't one of them."
run "tug connection add cpanel-direct --host 127.0.0.1 --port 13306 --database acct_shop --user acct_user"
tug connection add cpanel-direct --host 127.0.0.1 --port 13306 --database acct_shop --user acct_user
story "→ Refused. The VPS *is* allowed, so TugDB reaches the database through an SSH tunnel via the VPS."
pause

title "2. Register both ends through the VPS"
run "tug connection add cpanel --host src-cpanel ... --ssh-host 127.0.0.1 --ssh-port 2222 --ssh-user deploy"
tug connection add cpanel --host src-cpanel --database acct_shop --user acct_user --ssh-host 127.0.0.1 --ssh-port 2222 --ssh-user deploy --ssh-key "$KEY"
run "tug connection add vps-mariadb --host dst-mariadb ... --ssh-host 127.0.0.1 --ssh-port 2222 --ssh-user deploy"
tug connection add vps-mariadb --host dst-mariadb --database acct_shop --user restorer --ssh-host 127.0.0.1 --ssh-port 2222 --ssh-user deploy --ssh-key "$KEY"
pause

title "3. Inspect the source"
run "tug inspect cpanel"
tug inspect cpanel
pause

title "4. Ask TugDB whether this migration will work"
run "tug plan cpanel vps-mariadb"
tug plan cpanel vps-mariadb
story ""
story "→ TugDB refuses: two routines can't be read by acct_user, so they would be lost."
story "  It also warns that objects owned by acct_olddev will break on the new server."
pause

title "5. Do it the usual way: the 20-line script"
story "Meanwhile, a developer who skips the checks runs mydumper | myloader on the VPS."
story "(Defaults already fail on cPanel; these flags are the ones that make it run at all:"
story " $SCRIPT_FLAGS)"
$LAB baseline dst-mariadb src-cpanel "$SCRIPT_FLAGS" 2>&1 | grep -vE "^$|master position|trx-tables options"
story ""
story "→ myloader crashed near the end. Did the data arrive? Ask the independent oracle:"
$LAB oracle 13309
story ""
story "→ Every row arrived, so row counts look perfect. But the view was left as a plain table,"
story "  and the procedure and function are gone: mydumper wrote '(null);' where their code should be."
pause

title "6. Fix what plan said, and plan again"
story "Following plan's hint, the hosting provider grants acct_user read access to routine definitions."
c src-cpanel mariadb -uroot -proot-pass -e "GRANT SELECT ON mysql.proc TO 'acct_user'@'172.30.0.10'; GRANT SELECT ON mysql.proc TO 'acct_user'@'172.30.0.20';" 2>/dev/null
c dst-mariadb mariadb -uroot -proot-pass -e "DROP DATABASE IF EXISTS acct_shop" 2>/dev/null
run "tug plan cpanel vps-mariadb"
tug plan cpanel vps-mariadb | sed -n '/^Warnings/,/^$/p'
pause

title "7. The script again, now with readable routines"
$LAB baseline dst-mariadb src-cpanel "$SCRIPT_FLAGS" 2>&1 | grep -E "exit code"
$LAB oracle 13309 2>/dev/null | grep -E "dates_edge|functions|sql_mode|ORACLE"
story ""
story "→ myloader reports success, every row count matches, every object is there. A script user would"
story "  declare victory. But some dates were changed silently (2024-02-30 became 0000-00-00), and the"
story "  trigger and routines now run under another sql_mode. And when the app is used:"
run "INSERT INTO orders (id, customer_id, total, status) VALUES (1, 1, 10, 'new')"
c dst-mariadb mariadb -uroot -proot-pass acct_shop -e "INSERT INTO orders (id,customer_id,total,status) VALUES (1,1,10,'new')" 2>&1 | tail -1
story ""
story "→ New orders fail: the trigger's owner (acct_olddev) doesn't exist on the VPS."
story "  'tug plan' warned about exactly this in step 4, before anything was copied."
pause

title "What this shows"
story "• The script needed three non-default flags just to run on cPanel, crashed once, and"
story "  then 'succeeded' with changed dates and an app that can't take orders."
story "• tug plan predicted the crash and the broken trigger up front, in seconds, without copying data."
story "  tug migrate keeps the dates and the sql_mode."
story "• Matching rows are not a working migration: TugDB's verification also checks objects and owners."
story ""
story "Explore further: tests/lab/README.md"
