#!/bin/sh
# Install the lab's public key for the deploy user, then run sshd in the foreground.
set -e
install -d -m 700 -o deploy -g deploy /home/deploy/.ssh
install -m 600 -o deploy -g deploy /lab/authorized_keys /home/deploy/.ssh/authorized_keys
chown deploy:deploy /staging
exec /usr/sbin/sshd -D -e
