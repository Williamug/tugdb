# A stand-in for the user's VPS: Ubuntu, SSH (key auth only), and the tools
# TugDB's runner will use. It is the destination-side runner host (ADR 0003).
FROM ubuntu:24.04

ARG MYDUMPER_VERSION=1.0.19-1

# Ubuntu's own mydumper package is 0.10.1 (2019): too old. Use the official release.
RUN apt-get update \
 && apt-get install -y --no-install-recommends openssh-server ca-certificates curl zstd mariadb-client sudo \
 && curl -fsSL -o /tmp/mydumper.deb \
      "https://github.com/mydumper/mydumper/releases/download/v${MYDUMPER_VERSION}/mydumper_${MYDUMPER_VERSION}.noble_$(dpkg --print-architecture).deb" \
 && apt-get install -y --no-install-recommends /tmp/mydumper.deb \
 && rm -rf /tmp/mydumper.deb /var/lib/apt/lists/* \
 && mydumper --version && myloader --version

RUN useradd -m -s /bin/bash deploy \
 && mkdir -p /run/sshd /staging \
 && chown deploy:deploy /staging \
 && sed -i -e 's/^#\?PasswordAuthentication.*/PasswordAuthentication no/' \
           -e 's/^#\?PermitRootLogin.*/PermitRootLogin no/' /etc/ssh/sshd_config \
 && ssh-keygen -A

COPY entrypoint.sh /entrypoint.sh
RUN chmod +x /entrypoint.sh
EXPOSE 22
ENTRYPOINT ["/entrypoint.sh"]
