# Your first real migration

A step-by-step walk-through for moving a real website's database with TugDB: from a shared host (cPanel) or any MySQL/MariaDB server, to a VPS you control. It covers everything between "I have nothing installed" and "the site runs on the new server".

> **Status of this guide.** It was written for v1.0.0-rc.1 and updated for v1.0.0-rc.2. Every TugDB step in it has been run in the [test lab](test-lab.md), which imitates a cPanel host and a VPS. It has **not yet been followed on real hosting**. If a step goes differently on your servers, that is exactly what the release candidate is for: note it in [the record sheet](#record-sheet) and [report it](https://github.com/Williamug/tugdb/issues).

**Use a test site first,** or a copy of a real one: something you can migrate twice without anyone noticing.

## How it fits together

```
 your computer                      VPS (destination)                 source host (cPanel)
 ┌───────────┐   SSH (commands)   ┌──────────────────────┐  MySQL   ┌──────────────┐
 │    tug    │ ─────────────────▶ │ runner  →  MariaDB/  │ ◀─────── │ site's       │
 └───────────┘                    │ MyDumper   MySQL     │  (read)  │ database     │
                                  └──────────────────────┘          └──────────────┘
```

- `tug` on your computer plans and gives instructions. It copies a small runner to the VPS over SSH, and the runner does the work there.
- The data goes **straight from the source to the VPS**, never through your computer. Closing your laptop doesn't stop the migration.
- So it is the **VPS** that must be allowed to read the source database, not your computer.
- The source is only ever read.

## Checklist

Gather these before you start. Steps 2 and 3 show how to set up what's missing.

| | What | Where to find it |
|---|---|---|
| ☐ | **Source:** database host, name, user and password | cPanel → *MySQL Databases*; or the site's config (`wp-config.php`: `DB_HOST`, `DB_NAME`, `DB_USER`, `DB_PASSWORD`) |
| ☐ | **Source host name for remote access** | Often your domain or the server name in cPanel's sidebar; `localhost` in `wp-config.php` means "the database on the web server itself", which from outside is that server's name |
| ☐ | **VPS:** address, SSH user, SSH key | Your VPS provider |
| ☐ | **VPS:** Linux on x86_64 (amd64) or ARM (aarch64) | `uname -sm` on the VPS |
| ☐ | **VPS:** MySQL or MariaDB installed and running | Step 2 |
| ☐ | **VPS:** MyDumper/MyLoader **1.0 or newer** | Step 2 |
| ☐ | **VPS:** free disk in the SSH user's home: about a third of the database size | `df -h ~` on the VPS; TugDB checks too |
| ☐ | **VPS's public IP address** | Your provider's dashboard |
| ☐ | **A backup of the source** | cPanel → *Backup*, or your host's tool |

## 1. Install TugDB on your computer

macOS or Linux (on Windows, use WSL):

```bash
curl -fsSL https://raw.githubusercontent.com/Williamug/tugdb/main/scripts/install.sh | TUGDB_VERSION=v1.0.0-rc.2 sh
tug version
```

- Expected: `TugDB v1.0.0-rc.2 (commit …)`, the commit the release was built from.
- `TUGDB_VERSION` is needed while only release candidates exist. Once v1.0.0 is out, leave it off.
- The script checks the download against the release's checksums, installs into `~/.local/share/tugdb`, and links `~/.local/bin/tug`. If `~/.local/bin` isn't in your PATH, it prints the line to add.
- Other ways to install: [Getting started](getting-started.md#1-install).

## 2. Prepare the VPS

All of this runs **on the VPS**. Connect from your computer once:

```bash
ssh -i ~/.ssh/id_ed25519 -o StrictHostKeyChecking=accept-new deploy@vps.example.com
```

Replace the key, user and address with yours. `accept-new` saves the VPS's host key in `~/.ssh/known_hosts`, as answering "yes" would. `tug` needs it there and refuses a server whose key is unknown or has changed.

### 2a. Check what's there

```bash
uname -sm                                  # Linux x86_64 or Linux aarch64
mydumper --version; myloader --version     # 1.0 or newer?
mysql --version || mariadb --version       # the database server's client
df -h ~                                    # free disk in your home folder
```

### 2b. Install MyDumper/MyLoader 1.0+ (if missing or older)

Distribution packages are usually far too old (Ubuntu 24.04 ships 0.10, from 2019). Use the [official releases](https://github.com/mydumper/mydumper/releases). On Ubuntu or Debian, pick the `.deb` for your release and architecture from the newest release's file list. The lab installs 1.0.19 on Ubuntu 24.04 ("noble") like this:

```bash
V=1.0.19-1      # the newest version on the releases page
curl -fsSL -o /tmp/mydumper.deb \
  "https://github.com/mydumper/mydumper/releases/download/v$V/mydumper_$V.noble_$(dpkg --print-architecture).deb"
sudo apt-get install -y /tmp/mydumper.deb
mydumper --version
```

Replace `noble` with your release's name if it differs (`lsb_release -cs` prints it). For other distributions, the releases page has `.rpm` packages. TugDB never installs software on your server itself.

### 2c. A database user for the restore

The runner restores into the VPS's database as a user you choose. Create one in the VPS's database (`sudo mysql` or `sudo mariadb`), with your own password:

```sql
CREATE USER 'tugdb'@'127.0.0.1' IDENTIFIED BY 'a-long-random-password';
GRANT ALL PRIVILEGES ON shop.* TO 'tugdb'@'127.0.0.1';
```

- `127.0.0.1`, not `localhost`: TugDB connects over TCP (through SSH, then to `127.0.0.1:3306`), and MySQL may not match a TCP connection to a `localhost` account.
- `shop` is the database name on the VPS. TugDB creates it if it doesn't exist yet; `ALL PRIVILEGES ON shop.*` allows that.
- Restoring as such a user was tested in the lab with MariaDB (SP-08 finding 30).
- **MySQL 8 and a site with triggers or stored functions** (WooCommerce and many plugins have some): MySQL 8 turns binary logging on by default, and then an ordinary user may not create them (failure F31). From v1.0.0-rc.2, `plan` stops you with *"The destination writes a binary log and doesn't trust function creators"*. With rc.1 it says feasible, and the restore then fails with `ERROR 1419 … You do not have the SUPER privilege and binary logging is enabled`. Either way, do one of these:
  - allow it on the server: `SET GLOBAL log_bin_trust_function_creators = 1;` (tested in the lab), plus `log_bin_trust_function_creators = 1` under `[mysqld]` in the server's configuration so it survives a restart;
  - or restore as a user with global rights: `GRANT ALL PRIVILEGES ON *.* TO 'tugdb'@'127.0.0.1';` (what the lab's restore users have).

  MariaDB applies the same rule when its binary log is on; it is off by default. A function declared with none of DETERMINISTIC, NO SQL or READS SQL DATA is refused even for an administrator (ERROR 1418); `plan` names such functions, and the first option fixes them too.

## 3. Let the VPS read the source

### 3a. On a cPanel host

cPanel → *Databases* → **Remote MySQL** → add the **VPS's public IP address**. Some hosts don't offer remote MySQL at all, or only on request: ask their support.

The source user needs to read everything: `SELECT`, plus `SHOW VIEW`, `TRIGGER`, `EVENT` and `EXECUTE` if the site has those objects. cPanel's *MySQL Databases* page grants "ALL PRIVILEGES" on a database to a user, which covers them. `plan` tells you if anything is missing.

### 3b. Check from the VPS

Still on the VPS:

```bash
mysql -h source-host.example.com -u cpuser_shop -p -e 'SELECT VERSION()'
```

It asks for the source password. A version number means the path works. A timeout usually means the IP isn't allowed yet, or the host's firewall blocks port 3306; "Access denied" means a wrong password, or a user that isn't allowed from that IP.

Leave the VPS now (`exit`). Everything else runs on your computer.

## 4. Register the two databases

Back on your computer. Passwords are asked for at a hidden prompt, tested, and kept in your computer's credential store (macOS Keychain), never in files or the command line.

**The source, reached through the VPS:**

```bash
tug connection add old --host source-host.example.com --database cpuser_shop --user cpuser_shop \
    --ssh-host vps.example.com --ssh-user deploy --ssh-key ~/.ssh/id_ed25519
```

Going through the VPS means `plan` reads the source over the same route the runner will use, so only the VPS's IP needs remote access. The host name is looked up on the VPS.

**The destination, the database on the VPS itself:**

```bash
tug connection add new --host 127.0.0.1 --database shop --user tugdb \
    --ssh-host vps.example.com --ssh-user deploy --ssh-key ~/.ssh/id_ed25519
```

Then:

```bash
tug connection list
tug connection test old
tug connection test new
```

Add `--ssh-port` if SSH isn't on port 22, and `--ssh-passphrase` if your key has one. Without `--ssh-key`, `tug` uses your ssh-agent.

## 5. Plan

```bash
tug plan old new
```

`plan` only reads. It ends with **Assessment: feasible** or **NOT feasible**.

- **Blockers** must be fixed first: each one comes with a hint (→). The [troubleshooting](../troubleshooting.md) page lists the messages and their fixes.
- **Warnings** are risks to understand. On shared hosting expect some of these:
  - *non-InnoDB tables* or *no RELOAD privilege*: no consistent snapshot, so stop the site's writes before the final copy (step 7);
  - *owned by …* (views, triggers or routines with another owner; an ordinary destination user always gets this): pass `--definers reown` to `migrate`;
  - *FLOAT columns*: copied to 6 significant digits, as by every dump tool;
  - *tables without a key*: copied whole.
- **Notes** are context, such as how busy the source is.

If you get stuck, save the output: `tug plan old new > plan.txt`.

## 6. A rehearsal while the site stays online

The first migration is a rehearsal. The site keeps running on the old host, and you see how long the copy takes and whether the site works with the new database.

```bash
tug migrate old new --definers reown
```

(`--definers reown` only if `plan` asked for it.) `migrate` shows a summary and asks for confirmation. Then:

```
Deploying the runner to deploy@vps.example.com…
[1/5] preflight ✓   tools, reachability from the VPS, disk space
[2/5] extract   ✓   the source is dumped to the VPS
[3/5] restore   ✓   loaded into the VPS's database
[4/5] verify    ✓   every row compared by checksum, all objects present
[5/5] cleanup   ✓   staged dump deleted
Migration mig-… copied, but the source changed during the copy.
Not verified, because they changed: wp_options, wp_posts. Everything else is.
```

On a live site, that last message is the normal result: visitors changed something while it was being copied. If nothing changed, it says `completed`.

- **Ctrl-C only detaches.** The migration keeps running on the VPS. Reattach with `tug status <id> --follow`.
- **If the site gets busy,** the work on the source pauses on its own while more than 25 queries run (`--max-load`), and resumes when it calms down.
- **"copied" is enough for a rehearsal, not for the move:** the tables it names couldn't be compared with a source that had moved on.
- **"completed" means verified:** the copy has the same rows with the same content, and the same views, triggers, routines and events.

Then try the site against the copy, if you can do that without real visitors: for example a staging copy of the site on the VPS, pointed at the `shop` database there.

## 7. The real move (cut-over)

When the rehearsal went well:

1. **Stop the site's writes on the old host.** Turn on maintenance mode (for WordPress, a maintenance plugin), or stop the app. Orders or comments written after this step would not be in the copy.
2. **Copy again, replacing the rehearsal:**

   ```bash
   tug migrate old new --definers reown --overwrite
   ```

   `--overwrite` replaces the tables from the rehearsal. This time it must end with `completed`. If it says `copied`, something is still writing to the old database: find it, stop it, and run this again.
3. **Point the site at the new database:** the site's config on the new server (`wp-config.php`: `DB_HOST` `localhost`, `DB_NAME` `shop`, and the user and password your site will use there), then move DNS to the VPS as usual. Give the site its own database user. `tugdb` is the restore user.
4. **Check the site.** Log in, open pages, place a test order.
5. **Keep the old host as it is for a few days.** TugDB never changed it, so going back is pointing DNS and config back.

Compare again at any time (both sides only read):

```bash
tug verify old new
```

## 8. If something goes wrong

| Situation | What to do |
|---|---|
| `plan` or `migrate` stops with a message | Look it up in [troubleshooting](../troubleshooting.md). |
| The migration failed or stopped | `tug status <id>` and `tug logs <id>`. For the dump or restore tool's own output, add `--tool extract` or `--tool restore`. |
| It was interrupted (VPS rebooted, runner killed) | `tug resume <id>`: tables already verified are kept; the rest is copied again. |
| Verification failed | `tug status <id>` shows what differs; the staged dump stays on the VPS for diagnosis. Nothing is lost on the source. |
| Anything unexpected | Fill in the [record sheet](#record-sheet) and [open an issue](https://github.com/Williamug/tugdb/issues). Never paste passwords. |

## 9. Afterwards

- **Remote MySQL:** remove the VPS's IP on the old host when you no longer need it.
- **Connections:** `tug connection remove old` (and `new`). This forgets them and their passwords; the databases are untouched. Do it last: `tug status <id>` and `tug logs` reach the VPS through them.
- **Leftover dumps:** `tug clean` lists what failed attempts left on the VPS, and `tug clean --all` deletes it. Each is a full copy of your data. Do this before removing the connections.
- **On the VPS,** `~/.tugdb` holds the runner and each migration's logs; staged dumps are already deleted after a verified migration. Delete the folder when you no longer need the logs: `rm -rf ~/.tugdb`.
- **The restore user:** drop it if the site uses its own: `DROP USER 'tugdb'@'127.0.0.1';`.

## Record sheet

For testing the release candidate, note these and send them back (no passwords, no customer data):

| | |
|---|---|
| TugDB version (`tug version`) | |
| Your computer (macOS/Linux, chip) | |
| Source: host type (cPanel? provider), server and version (from `plan`) | |
| Destination: VPS Linux, architecture, database server and version | |
| MyDumper version on the VPS | |
| Database size and number of tables (from `plan`) | |
| `plan` output | attach `plan.txt` |
| Rehearsal: result, duration of each stage | |
| Cut-over: result; did the site work? | |
| Anything that differed from this guide | |
| If something failed: `tug status <id>` and `tug logs <id>` | attach |
