# Troubleshooting

## TugDB

| Message | Cause | Fix |
|---|---|---|
| `Access denied for user 'x'@'1.2.3.4'` | Wrong password, or the server doesn't accept that user from your address. On cPanel, "Remote MySQL" allowlists IPs. | Check the password. On cPanel, connect through your VPS with `--ssh-host` (the VPS must be on the allowlist), or add your IP in cPanel → Remote MySQL. |
| `ssh: handshake failed: knownhosts: key is unknown` | The server isn't in `known_hosts`. | Connect once with `ssh user@host` and accept the key after checking its fingerprint. |
| `knownhosts: key mismatch` | The server's key changed since it was recorded, which can mean a reinstalled server or an attack. | Confirm with the server owner, then remove the old line with `ssh-keygen -R host` (for a non-standard port: `ssh-keygen -R '[host]:port'`). |
| `ssh key is encrypted` | The key has a passphrase. | Re-add the connection with `--ssh-passphrase`, or load the key into `ssh-agent` and leave out `--ssh-key`. |
| `no ssh key path given and SSH_AUTH_SOCK is not set` | No key and no agent. | Pass `--ssh-key`, or start `ssh-agent` and `ssh-add` your key. |
| `no terminal for a password prompt` | Running from a script. | Use `--password-stdin`, `--no-password`, or `TUGDB_<NAME>_PASSWORD`. |
| `write credential store …` | No keychain on this machine (common on headless Linux). | Set `TUGDB_<NAME>_PASSWORD` instead. |
| `connection "x" already exists` | A connection with that name exists. | `tug connection remove x`, then add it again. |
| `plan` exits with code 2 | The plan found blockers. | Read the Blockers section; each one has a fix (→). |

## Test lab

| Problem | Fix |
|---|---|
| `Cannot connect to the Docker daemon` | `colima start` (needed after every reboot). |
| `docker: 'compose' is not a docker command` | Add `"cliPluginsExtraDirs": ["/opt/homebrew/lib/docker/cli-plugins"]` to `~/.docker/config.json`. |
| `port is already allocated` | Something else uses 13306–13309, 2222 or 8474. Stop it, or run `make lab-down` if it's an old lab. |
| A container stays unhealthy | `docker compose -f tests/lab/compose.yml logs <name>`. Low memory is the usual cause: give Colima more (`colima stop && colima start --memory 6`). |
| `Unknown database 'acct_shop'` from the oracle | Nothing has been migrated to that destination yet. Run `make lab-baseline` first. |
| SSH to the VPS fails after `make lab-down && make lab-up` | The VPS got a new host key; `make lab-up` records it again. Run `make lab-up` once more if it was interrupted. |
| The demo shows different results | It resets itself at the start; if a previous run was interrupted, run it again. `make lab-down && make lab-up && make lab-seed` gives a completely fresh lab. |
