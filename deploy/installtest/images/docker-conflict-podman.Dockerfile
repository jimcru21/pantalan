# A Node running podman with its docker command, podman-docker, which
# Pantalan refuses: it wants Docker CE from Docker's apt repo and never
# removes a Docker for you.
#
# BASE is this distro's bare image.
ARG BASE
FROM ${BASE}

RUN export DEBIAN_FRONTEND=noninteractive \
 && apt-get update \
 && apt-get install -y --no-install-recommends podman-docker \
 && rm -rf /var/lib/apt/lists/*
