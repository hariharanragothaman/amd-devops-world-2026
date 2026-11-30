#!/usr/bin/env bash
# Pulls the one third-party image the cluster runs as is and loads it, so
# nothing is pulled on stage. Run once, on a good network. (The Git server
# image is built locally from Alpine by `make images`.)
set -euo pipefail

PROFILE="${PROFILE:-devopsworld}"
REDIS_IMAGE="${REDIS_IMAGE:-redis:7.4-alpine}"

if minikube -p "$PROFILE" image ls 2>/dev/null | grep -q "/${REDIS_IMAGE}\$"; then
  echo "$REDIS_IMAGE: already in cluster"
  exit 0
fi

if ! docker image inspect "$REDIS_IMAGE" >/dev/null 2>&1; then
  docker pull "$REDIS_IMAGE"
fi
minikube -p "$PROFILE" image load "$REDIS_IMAGE"
echo "$REDIS_IMAGE: loaded into cluster"
