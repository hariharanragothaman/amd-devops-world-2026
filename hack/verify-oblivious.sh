#!/usr/bin/env bash
# Checks, rather than claims, that the workers cannot see the watcher, and
# that the watcher can only read.
#
#   verify-oblivious.sh                   static and RBAC checks (a few seconds)
#   verify-oblivious.sh --probe-network   also start a pod in the workers
#                                         namespace and try to connect to the
#                                         watcher (adds about 6 seconds)
set -uo pipefail
cd "$(dirname "$0")/.."
source hack/lib.sh

WORKER_NAMESPACES=(workers queue source)
WATCHER_NAMESPACE=oblivious-system
WATCHER_SA="system:serviceaccount:${WATCHER_NAMESPACE}:watcher"
WATCHER_MODULE="github.com/hariharanragothaman/amd-devops-world-2026/watcher"
WORKERS_MODULE="github.com/hariharanragothaman/amd-devops-world-2026/workers"
# Any of these appearing on the worker side would be the worker knowing.
MENTIONS='oblivious|watcher'

probe_network=false
[[ "${1:-}" == "--probe-network" ]] && probe_network=true

passed=0
failed=0
pass() { printf '  PASS  %s\n' "$1"; passed=$((passed + 1)); }
fail() { printf '  FAIL  %s\n' "$1"; [[ -n "${2:-}" ]] && printf '%s\n' "$2" | sed 's/^/          /'; failed=$((failed + 1)); }
info() { printf '  INFO  %s\n' "$1"; }
check() { # description, offending output (empty means pass)
  if [[ -z "$2" ]]; then pass "$1"; else fail "$1" "$2"; fi
}

# granted_resources IDENTITY NAMESPACE: "resource [verbs]" for every resource
# rule the identity holds in the namespace, minus what every authenticated
# identity is given by default.
granted_resources() {
  k auth can-i --list --as="$1" -n "$2" 2>/dev/null \
    | awk 'NR > 1 && $1 !~ /^\[/ { verbs = $0; sub(/^.*\] +\[/, "[", verbs); print $1, verbs }' \
    | grep -vE '^(selfsubject[a-z]+\.[a-z.0-9]+|clustertrustbundles\.certificates\.k8s\.io) ' || true
}

echo
echo "Can the workers see the watcher?"
echo
echo " In the repository"

check "worker, queue and Git server manifests, and demo inputs, never mention the watcher" \
  "$(grep -rniE "$MENTIONS" deploy/workers deploy/queue deploy/source gitserver demo 2>/dev/null)"

check "worker source never mentions the watcher" \
  "$(grep -rniE "$MENTIONS" workers --include='*.go' --include='go.mod' --include='Dockerfile' 2>/dev/null)"

imports="$( (cd workers && go list -deps ./... 2>&1 | grep -F "$WATCHER_MODULE") ; (cd watcher && go list -deps ./... 2>&1 | grep -F "$WORKERS_MODULE") )"
check "separate Go modules, neither importing the other" "$imports"

echo
echo " In the cluster"

leaks=""
for ns in "${WORKER_NAMESPACES[@]}"; do
  found="$(k get deploy,rs,pod,cm,sa,svc,role,rolebinding,netpol,lease -n "$ns" -o yaml 2>/dev/null | grep -niE "$MENTIONS" | head -5)"
  [[ -n "$found" ]] && leaks+="namespace $ns:"$'\n'"$found"$'\n'
done
check "no object in namespaces ${WORKER_NAMESPACES[*]} refers to the watcher" "$leaks"

grants=""
accounts=0
for ns in "${WORKER_NAMESPACES[@]}"; do
  for sa in $(k get sa -n "$ns" -o jsonpath='{.items[*].metadata.name}'); do
    accounts=$((accounts + 1))
    got="$(granted_resources "system:serviceaccount:${ns}:${sa}" "$WATCHER_NAMESPACE")"
    [[ -n "$got" ]] && grants+="${ns}/${sa} in ${WATCHER_NAMESPACE}: ${got}"$'\n'
    if [[ "$(k auth can-i list namespaces --as="system:serviceaccount:${ns}:${sa}" 2>/dev/null)" == "yes" ]]; then
      grants+="${ns}/${sa} can list namespaces"$'\n'
    fi
  done
done
check "none of the ${accounts} worker ServiceAccounts can read anything in ${WATCHER_NAMESPACE}, or list namespaces" "$grants"

check "the watcher has no Service: there is no name for a worker to resolve" \
  "$(k get svc -n "$WATCHER_NAMESPACE" -o name 2>/dev/null)"

rules_elsewhere="$(k get cm -A -l app.kubernetes.io/part-of=oblivious -o jsonpath='{range .items[*]}{.metadata.namespace}/{.metadata.name}{"\n"}{end}' 2>/dev/null | grep -v "^${WATCHER_NAMESPACE}/")"
if k get cm watcher-rules -n "$WATCHER_NAMESPACE" >/dev/null 2>&1; then
  check "the watcher's rules exist only in ${WATCHER_NAMESPACE}" "$rules_elsewhere"
else
  fail "the watcher's rules exist only in ${WATCHER_NAMESPACE}" "ConfigMap watcher-rules not found: is the watcher deployed?"
fi

echo
echo "Can the watcher do anything but read?"
echo

watcher_grants="$(granted_resources "$WATCHER_SA" workers)"
if [[ -z "$watcher_grants" ]]; then
  fail "the watcher's permissions in workers are read-only" "the watcher holds no permissions in workers: is it deployed?"
else
  check "the watcher's permissions in workers are read-only: $(echo "$watcher_grants" | awk '{print $1}' | sed 's/\..*//' | paste -sd, - | sed 's/,/, /g')" \
    "$(echo "$watcher_grants" | grep -vE ' \[(get|list|watch)( (get|list|watch))*\]$')"
fi

reach=""
for probe in "create exec" "get exec" "create attach" "get proxy" "create proxy" "create portforward" "get log"; do
  verb="${probe% *}"
  subresource="${probe#* }"
  # --subresource is required: `can-i get pods/proxy` would ask about a pod
  # named "proxy".
  if [[ "$(k auth can-i "$verb" pods --subresource="$subresource" -n workers --as="$WATCHER_SA" 2>/dev/null)" == "yes" ]]; then
    reach+="watcher can ${verb} pods/${subresource}"$'\n'
  fi
done
check "the watcher cannot exec, attach, proxy, port-forward or read logs in a worker pod" "$reach"

acl=""
expect_denied() { # user, command...
  local user="$1"; shift
  local out
  out="$(redis_admin ACL DRYRUN "$user" "$@" 2>&1)"
  [[ "$out" == *"no permissions"* ]] || acl+="queue user '${user}' may run: $* (${out})"$'\n'
}
expect_denied readonly XADD "$STREAM" '*' k v
expect_denied readonly XACK "$STREAM" "$GROUP" 0-0
expect_denied readonly XGROUP DESTROY "$STREAM" "$GROUP"
expect_denied readonly DEL "$STREAM"
check "the watcher's queue credential cannot add, ack or delete" "$acl"

acl=""
expect_denied worker CLIENT LIST
expect_denied worker ACL LIST
expect_denied worker ACL WHOAMI
check "the workers' queue credential cannot list other clients or users" "$acl"

# The watcher reads Git with no credential at all, so what it can do there is
# whatever anyone can do. The commit must exist before the push is tried, so
# an empty or failed probe is not mistaken for a refusal.
push="$(k exec -n source deploy/git -- sh -c '
  work="$(mktemp -d)"
  git clone -q "$REPO" "$work" && cd "$work" && git commit -q --allow-empty -m probe &&
    if git push -q git://127.0.0.1/shop-config.git HEAD:refs/heads/probe >/dev/null 2>&1; then echo accepted; else echo refused; fi
  rm -rf "$work"' 2>&1)"
if [[ "$push" == "refused" ]]; then
  pass "the Git server refuses a push over the network: the watcher can fetch and nothing more"
else
  fail "the Git server refuses a push over the network" "probe said: ${push:-nothing}"
fi

echo
echo "Can a worker open a connection to the watcher?"
echo

if ! k get netpol default-deny-ingress -n "$WATCHER_NAMESPACE" >/dev/null 2>&1; then
  fail "NetworkPolicy default-deny-ingress is present in ${WATCHER_NAMESPACE}"
elif ! $probe_network; then
  info "NetworkPolicy default-deny-ingress is shipped. Enforcement depends on the CNI and was"
  info "not tested; rerun with --probe-network to test it from inside the workers namespace."
else
  watcher_ip="$(k get pod -n "$WATCHER_NAMESPACE" -l app.kubernetes.io/name=watcher -o jsonpath='{.items[0].status.podIP}' 2>/dev/null)"
  redis_image="$(k get deploy redis -n queue -o jsonpath='{.spec.template.spec.containers[0].image}')"
  # The control connection to the queue shows the probe pod has a working
  # network, so a blocked connection to the watcher means the policy did it.
  result="$(k run netprobe-$RANDOM -n workers --image="$redis_image" --image-pull-policy=IfNotPresent \
    --restart=Never --rm -i --quiet --command -- sh -c "
      nc -z -w 3 redis.queue.svc 6379 && echo control=ok || echo control=failed
      wget -q -T 3 -O /dev/null http://${watcher_ip}:8080/healthz && echo watcher=reachable || echo watcher=blocked
    " 2>/dev/null)"
  case "$result" in
    *control=ok*watcher=blocked*)
      pass "a pod in workers reached the queue but could not connect to the watcher at ${watcher_ip}:8080: the NetworkPolicy is enforced" ;;
    *control=ok*watcher=reachable*)
      fail "a pod in workers connected to the watcher at ${watcher_ip}:8080" \
        "The NetworkPolicy is shipped but this cluster's CNI does not enforce it." ;;
    *)
      info "network probe was inconclusive (the probe pod could not reach the queue either): ${result//$'\n'/ }" ;;
  esac
fi

echo
if (( failed > 0 )); then
  echo "${passed} passed, ${failed} FAILED"
  exit 1
fi
echo "${passed} passed, 0 failed"
