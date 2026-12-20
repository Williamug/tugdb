# Point the tug command in this terminal at the test lab.
#
#   source tests/lab/env.sh      (run from the repository root)
#
# Afterwards `tug ...` uses the lab's own state folder, SSH trust and
# passwords, never your real ones. Open a new terminal to undo it.

if [ ! -f tests/lab/compose.yml ]; then
  echo "Run this from the TugDB repository root: source tests/lab/env.sh" >&2
  return 1 2>/dev/null || exit 1
fi

export TUGDB_HOME="$PWD/tests/lab/.secrets/tug-home"
export TUGDB_SSH_KNOWN_HOSTS="$PWD/tests/lab/.secrets/known_hosts"
# Lab-only passwords (see docs/guides/test-lab.md). Real connections keep
# theirs in the OS credential store.
export TUGDB_CPANEL_PASSWORD=cpanel-pass
export TUGDB_CPANEL_DIRECT_PASSWORD=cpanel-pass
export TUGDB_VPS_MARIADB_PASSWORD=restorer-pass
export TUGDB_VPS_MYSQL_PASSWORD=restorer-pass
export PATH="$PWD/bin:$PATH"

echo "tug now talks to the test lab in this terminal. Try: tug connection list"
