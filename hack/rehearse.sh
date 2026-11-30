#!/usr/bin/env bash
# Runs the whole demo unattended, times each beat, and fails if a beat misses
# its budget or a worker pod ever stops looking healthy.
#
#   rehearse.sh                 reset, then run every beat
#   rehearse.sh --screenshots   also capture docs/img/NN-*.png at each beat
#                               (needs `make dashboard` running)
set -euo pipefail
cd "$(dirname "$0")/.."
source hack/lib.sh

FINDING_BUDGET="${FINDING_BUDGET:-30}"   # seconds from fault to finding
CLEAR_BUDGET="${CLEAR_BUDGET:-45}"       # seconds from `make recover` to no findings
RESET_BUDGET="${RESET_BUDGET:-30}"

screenshots=false
[[ "${1:-}" == "--screenshots" ]] && screenshots=true

results=()
failed=false

record() { # label seconds budget
  local verdict="ok"
  if (( $2 > $3 )); then verdict="OVER BUDGET"; failed=true; fi
  results+=("$(printf '%-44s %4ss   budget %3ss   %s' "$1" "$2" "$3" "$verdict")")
}

active_reasons() {
  local pod
  pod="$(k get pod -n oblivious-system -l app.kubernetes.io/name=watcher \
    --sort-by=.metadata.creationTimestamp -o jsonpath='{.items[-1:].metadata.name}')"
  k get --raw "/api/v1/namespaces/oblivious-system/pods/${pod}:8080/proxy/api/findings" 2>/dev/null \
    | python3 -c 'import json, sys
for f in json.load(sys.stdin)["active"]:
    print(f["reason"])' 2>/dev/null || true
}

# wait_until COMMAND TIMEOUT: echoes the seconds it took; fails on timeout.
wait_until() {
  local start=$SECONDS
  until eval "$1"; do
    if (( SECONDS - start >= $2 )); then echo $(( SECONDS - start )); return 1; fi
    sleep 1
  done
  echo $(( SECONDS - start ))
}

has_finding() { active_reasons | grep -qx "$1"; }
flag_is() { [[ "$(k get cm feature-flags -n workers -o jsonpath="{.data.$1}" 2>/dev/null)" == "$2" ]]; }
no_findings() { [[ -z "$(active_reasons)" ]]; }

assert_workers_green() { # context
  local bad
  bad="$(k get pods -n workers -o jsonpath='{range .items[*]}{.metadata.name}{" ready="}{.status.containerStatuses[0].ready}{" restarts="}{.status.containerStatuses[0].restartCount}{"\n"}{end}' \
    | grep -v 'ready=true restarts=0$' || true)"
  if [[ -n "$bad" ]]; then
    echo "FAIL ($1): a worker pod does not look healthy, so the demo's premise is broken:"
    echo "$bad"
    exit 1
  fi
  echo "    worker pods: all Ready, 0 restarts ($1)"
}

shot() {
  if $screenshots; then hack/screenshot.sh "$1" light >/dev/null && echo "    captured docs/img/$1.png"; fi
}

# HOLD keeps each stuck state on screen for this many seconds before moving
# on. hack/record.sh sets it so the recording dwells on the findings.
HOLD="${HOLD:-0}"

# beat announces a step. hack/record.sh sets BEAT_FILE to caption its frames.
beat() {
  echo "==> $1"
  if [[ -n "${BEAT_FILE:-}" ]]; then echo "$1" > "$BEAT_FILE"; fi
}

beat "Reset to a clean start"
start=$SECONDS
hack/recover.sh --reset >/dev/null
record "reset to healthy" $(( SECONDS - start )) "$RESET_BUDGET"

beat "Healthy: both layers agree"
for _ in $(seq 1 10); do
  if ! no_findings; then
    echo "FAIL: findings while healthy: $(active_reasons | tr '\n' ' ')"
    exit 1
  fi
  sleep 2
done
assert_workers_green "healthy baseline"
shot 01-healthy

if [[ -x hack/verify-oblivious.sh ]]; then
  beat "verify-oblivious: the workers cannot see the watcher"
  start=$SECONDS
  hack/verify-oblivious.sh >/dev/null
  record "verify-oblivious" $(( SECONDS - start )) 20
fi

beat "A good commit: Git moves and the cluster follows"
demo/git-commit.sh checkout_v2 on "turn on checkout v2" >/dev/null
took="$(wait_until 'flag_is checkout_v2 on' 30)" || { echo "FAIL: a good commit was not applied after ${took}s"; exit 1; }
record "good commit -> applied in the cluster" "$took" 10
sleep 4
if ! no_findings; then
  echo "FAIL: findings after a good commit: $(active_reasons | tr '\n' ' ')"
  exit 1
fi

beat "Scenario A: poison widget applied, operator wedged"
start=$SECONDS
k apply -f demo/poison-widget.yaml >/dev/null
took="$(wait_until 'has_finding LeaseNotRenewed' 60)" || { echo "FAIL: no LeaseNotRenewed after ${took}s"; exit 1; }
record "A: poison widget -> LeaseNotRenewed" "$took" "$FINDING_BUDGET"
wait_until 'has_finding SpecNotObserved' 60 >/dev/null || { echo "FAIL: no SpecNotObserved"; exit 1; }
record "A: poison widget -> SpecNotObserved" $(( SECONDS - start )) "$FINDING_BUDGET"
assert_workers_green "operator wedged"
shot 02-operator-wedged
sleep "$HOLD"

beat "Scenario B: poison job enqueued, build agent wedged"
demo/poison-job.sh >/dev/null
took="$(wait_until 'has_finding QueueStalled' 60)" || { echo "FAIL: no QueueStalled after ${took}s"; exit 1; }
record "B: poison job -> QueueStalled" "$took" "$FINDING_BUDGET"
assert_workers_green "both wedged"
shot 03-both-wedged
sleep "$HOLD"

beat "Scenario C: poison commit merged, config syncer wedged"
demo/git-commit.sh holiday_banner on "turn on the holiday banner" --fault >/dev/null
took="$(wait_until 'has_finding GitNotApplied' 60)" || { echo "FAIL: no GitNotApplied after ${took}s"; exit 1; }
record "C: poison commit -> GitNotApplied" "$took" "$FINDING_BUDGET"
assert_workers_green "all three wedged"
shot 04-all-three-wedged
sleep "$HOLD"

beat "Recover: poison inputs removed, commit reverted, workers restarted"
start=$SECONDS
hack/recover.sh >/dev/null
took="$(wait_until no_findings 90)" || { echo "FAIL: findings still active ${took}s after recover"; exit 1; }
record "recover -> no findings" $(( SECONDS - start )) "$CLEAR_BUDGET"
flag_is holiday_banner off || { echo "FAIL: the cluster does not match the reverted commit"; exit 1; }
shot 05-recovered

echo
printf '%s\n' "${results[@]}"
echo
if $failed; then
  echo "REHEARSAL FAILED: at least one beat was over budget"
  exit 1
fi
echo "REHEARSAL PASSED"
