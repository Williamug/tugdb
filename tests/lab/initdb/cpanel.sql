-- Simulates a cPanel shared-hosting MySQL account, as a hosting provider sets it up:
--   * Database and user names carry the account prefix ("acct_").
--   * The user has ALL on acct\_%.* only: no global privileges, so no RELOAD,
--     no REPLICATION, no SUPER.
--   * "Remote MySQL" allowlist: the user may connect only from allowlisted hosts,
--     here the VPS (172.30.0.10) and the fault-injection proxy (172.30.0.20).
--     A direct connection from the laptop is refused, as on real cPanel.
--   * Binary logging is off (see compose.yml).

CREATE DATABASE acct_shop CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;

CREATE USER 'acct_user'@'172.30.0.10' IDENTIFIED BY 'cpanel-pass';
CREATE USER 'acct_user'@'172.30.0.20' IDENTIFIED BY 'cpanel-pass';
CREATE USER 'acct_user'@'localhost'   IDENTIFIED BY 'cpanel-pass';
GRANT ALL PRIVILEGES ON `acct\_%`.* TO 'acct_user'@'172.30.0.10';
GRANT ALL PRIVILEGES ON `acct\_%`.* TO 'acct_user'@'172.30.0.20';
GRANT ALL PRIVILEGES ON `acct\_%`.* TO 'acct_user'@'localhost';

-- A second account user that owns triggers and procedures (their DEFINER).
-- It exists here but not on any destination: a classic migration failure (F6).
CREATE USER 'acct_olddev'@'localhost' IDENTIFIED BY 'olddev-pass';
GRANT ALL PRIVILEGES ON `acct\_%`.* TO 'acct_olddev'@'localhost';
