#!/usr/bin/env bash
# Creates the queue credentials. Passwords are generated here, never committed.
#
#   gen-secrets.sh queue     Redis ACL file with three users: admin, worker, readonly
#   gen-secrets.sh workers   worker credential, placed in the workers namespace
#   gen-secrets.sh watcher   read-only credential, placed in oblivious-system
#
# The read-only user is named for what it may do, not for who uses it, so
# nothing on the queue side names the watcher.
set -euo pipefail
source "$(dirname "$0")/lib.sh"

acl_field() {
  k get secret redis-acl -n queue -o "jsonpath={.data.$1}" | base64 --decode
}

apply_credentials() { # namespace username password
  k create secret generic queue-credentials -n "$1" \
    --from-literal=REDIS_USERNAME="$2" \
    --from-literal=REDIS_PASSWORD="$3" \
    --dry-run=client -o yaml | k apply -f - >/dev/null
  echo "secret $1/queue-credentials: user $2"
}

case "${1:-}" in
  queue)
    if k get secret redis-acl -n queue >/dev/null 2>&1; then
      echo "secret queue/redis-acl: already present"
      exit 0
    fi
    admin_pw="$(openssl rand -hex 16)"
    worker_pw="$(openssl rand -hex 16)"
    readonly_pw="$(openssl rand -hex 16)"
    acl="$(cat <<EOF
user default off
user admin on >${admin_pw} ~* &* +@all
user worker on >${worker_pw} ~${STREAM} +xadd +xreadgroup +xack +xgroup|create +ping +hello +auth +client|setinfo +client|setname
user readonly on >${readonly_pw} %R~${STREAM} +xinfo +xpending +xlen +ping +hello +auth +client|setinfo +client|setname
EOF
)"
    k create secret generic redis-acl -n queue \
      --from-literal=users.acl="$acl" \
      --from-literal=admin-password="$admin_pw" \
      --from-literal=worker-password="$worker_pw" \
      --from-literal=readonly-password="$readonly_pw" >/dev/null
    echo "secret queue/redis-acl: created"
    ;;
  workers)
    apply_credentials workers worker "$(acl_field worker-password)"
    ;;
  watcher)
    apply_credentials oblivious-system readonly "$(acl_field readonly-password)"
    ;;
  *)
    echo "usage: $0 queue|workers|watcher" >&2
    exit 2
    ;;
esac
