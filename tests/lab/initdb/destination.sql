-- Destination servers: an empty server with a restore user, as a fresh VPS has.
CREATE USER 'restorer'@'%' IDENTIFIED BY 'restorer-pass';
GRANT ALL PRIVILEGES ON *.* TO 'restorer'@'%';
