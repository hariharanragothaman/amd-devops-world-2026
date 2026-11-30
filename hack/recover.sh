#!/usr/bin/env bash
# Removes the poison inputs and restarts the wedged workers.
#
# Removing the input is not enough on its own in any of the three scenarios:
# the worker is still blocked on it, so each one is restarted as well.
#
#   recover.sh           what an on-call engineer would do after the watcher's finding
#   recover.sh --reset   also drops the queue backlog and the watcher's history,
#                        returning the demo to its starting state
set -euo pipefail
cd "$(dirname "$0")/.."
source hack/lib.sh

reset=false
[[ "${1:-}" == "--reset" ]] && reset=true

echo "==> removing the poison widget"
k delete -f demo/poison-widget.yaml --ignore-not-found

if $reset; then
  echo "==> dropping the build queue"
  redis_admin DEL "$STREAM" >/dev/null
else
  echo "==> acking build jobs stuck in the pending list"
  stuck="$(redis_admin XPENDING "$STREAM" "$GROUP" IDLE 5000 - + 100 2>/dev/null | awk 'NR % 4 == 1' || true)"
  if [[ -n "$stuck" ]]; then
    # shellcheck disable=SC2086
    redis_admin XACK "$STREAM" "$GROUP" $stuck >/dev/null
    echo "acked: $(echo $stuck)"
  else
    echo "none"
  fi
fi

echo "==> reverting the config repository"
k exec -n source deploy/git -- restore-seed "revert to the last good flags"

echo "==> restarting the workers"
k rollout restart -n workers deploy/widget-operator deploy/build-agent deploy/config-syncer
if $reset; then
  # Fresh pods everywhere, so every restart count on screen starts at 0.
  k rollout restart -n workers deploy/job-producer
  if k get deploy/watcher -n oblivious-system >/dev/null 2>&1; then
    k rollout restart -n oblivious-system deploy/watcher
    k rollout status -n oblivious-system deploy/watcher --timeout=60s
  fi
  k rollout status -n workers deploy/job-producer --timeout=60s
fi
k rollout status -n workers deploy/widget-operator --timeout=60s
k rollout status -n workers deploy/build-agent --timeout=60s
k rollout status -n workers deploy/config-syncer --timeout=60s

echo "==> waiting for a new leader to take the lease"
old_renew=""
for _ in $(seq 1 40); do
  holder="$(k get lease widget-operator -n workers -o jsonpath='{.spec.holderIdentity}' 2>/dev/null || true)"
  if [[ -n "$holder" ]] && k get pod "$holder" -n workers >/dev/null 2>&1; then
    renew="$(k get lease widget-operator -n workers -o jsonpath='{.spec.renewTime}')"
    if [[ -n "$old_renew" && "$renew" != "$old_renew" ]]; then
      echo "lease held and renewing: $holder"
      break
    fi
    old_renew="$renew"
  fi
  sleep 1
done

echo "done"
