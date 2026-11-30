#!/usr/bin/env bash
# Scenario B. Enqueues one build whose "subprocess" never exits. The agent
# that claims it waits forever, with no timeout.
set -euo pipefail
source "$(dirname "$0")/../hack/lib.sh"

id="$(redis_admin XADD "$STREAM" '*' repo payments sha deadbee ms 300 fault hang)"
echo "enqueued poison job $id on stream $STREAM"
