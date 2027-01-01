# A machine with its own administrator, as a container: systemd, Docker, SSH
# and a firewall rule, each from the distribution's own packages. Run it
# privileged (test/integration/harness/machine.go).
ARG BASE
FROM ${BASE}
ENV DEBIAN_FRONTEND=noninteractive container=docker
RUN . /etc/os-release \
    && case $ID in debian) compose="docker-cli docker-compose" ;; *) compose=docker-compose-v2 ;; esac \
    && apt-get update -q \
    && apt-get install -y -q --no-install-recommends systemd systemd-sysv dbus docker.io $compose \
        iptables iproute2 procps openssh-server ca-certificates \
    && rm -rf /var/lib/apt/lists/*
STOPSIGNAL SIGRTMIN+3
CMD ["/lib/systemd/systemd"]
