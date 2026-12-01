#!/usr/bin/env bash
# Exports the slide deck to a PDF, one slide per page, with headless Chrome.
# The PDF is a backup for a machine without this repository, and something
# to send people afterwards.
set -euo pipefail
cd "$(dirname "$0")/.."

chrome="${CHROME:-/Applications/Google Chrome.app/Contents/MacOS/Google Chrome}"
[[ -x "$chrome" ]] || { echo "Chrome not found at $chrome (set CHROME)" >&2; exit 1; }

out="slides/an-agent-the-other-agents-cant-see.pdf"
"$chrome" --headless=new --disable-gpu --no-first-run --no-pdf-header-footer \
  --virtual-time-budget=3000 --print-to-pdf="$PWD/$out" \
  "file://$PWD/slides/index.html" >/dev/null 2>&1
echo "$out"
