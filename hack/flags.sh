#!/usr/bin/env bash
# Prints the feature flags as Git has them and as the cluster has them.
set -euo pipefail
cd "$(dirname "$0")/.."
source hack/lib.sh

echo "Git, main:"
k exec -n source deploy/git -- sh -c '
  git -C "$REPO" log -1 --format="  %h  %s" main
  git -C "$REPO" show main:flags/feature-flags.yaml | sed -n "/^data:/,\$p" | tail -n +2'
echo "Cluster, ConfigMap workers/feature-flags:"
k get cm feature-flags -n workers \
  -o go-template='{{range $k, $v := .data}}  {{$k}}: "{{$v}}"{{"\n"}}{{end}}'
