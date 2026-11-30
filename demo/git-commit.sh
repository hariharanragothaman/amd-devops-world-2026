#!/usr/bin/env bash
# Commits one flag change to main in the shop-config repository, the way a
# merged pull request would.
#
#   demo/git-commit.sh checkout_v2 on "turn on checkout v2"
#   demo/git-commit.sh holiday_banner on "turn on the holiday banner" --fault
#
# --fault is scenario C: the commit also carries an annotation that the
# syncer's render step never returns from.
set -euo pipefail
source "$(dirname "$0")/../hack/lib.sh"

usage="usage: git-commit.sh FLAG VALUE MESSAGE [--fault]"
k exec -n source deploy/git -- set-flag "${1:?$usage}" "${2:?$usage}" "${3:?$usage}" ${4:+"$4"}
