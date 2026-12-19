-- A self-managed MySQL 8.0 source on a VPS: binlog on, a dedicated migration
-- user with sensible (not root) privileges.
CREATE DATABASE shop CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci;

CREATE USER 'migrator'@'%' IDENTIFIED BY 'migrator-pass';
GRANT SELECT, SHOW VIEW, TRIGGER, EVENT, LOCK TABLES ON shop.* TO 'migrator'@'%';
GRANT RELOAD, REPLICATION CLIENT, REPLICATION SLAVE, PROCESS ON *.* TO 'migrator'@'%';

CREATE USER 'acct_olddev'@'localhost' IDENTIFIED BY 'olddev-pass';
GRANT ALL PRIVILEGES ON shop.* TO 'acct_olddev'@'localhost';
