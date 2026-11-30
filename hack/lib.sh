#!/usr/bin/env bash
# Shared helpers for the demo scripts. Source this file; do not execute it.

KUBE_CONTEXT="${KUBE_CONTEXT:-devopsworld}"
STREAM="${STREAM:-builds}"
GROUP="${GROUP:-agents}"

k() {
  kubectl --context "$KUBE_CONTEXT" "$@"
}

# redis_admin runs redis-cli inside the Redis pod as the queue administrator.
# This is the cluster operator's own access, not a worker's and not the
# watcher's.
_redis_admin_pw=""
redis_admin() {
  if [[ -z "$_redis_admin_pw" ]]; then
    _redis_admin_pw="$(k get secret redis-acl -n queue -o jsonpath='{.data.admin-password}' | base64 --decode)"
  fi
  k exec -n queue deploy/redis -- env REDISCLI_AUTH="$_redis_admin_pw" redis-cli --user admin "$@"
}
