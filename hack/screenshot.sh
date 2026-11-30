#!/usr/bin/env bash
# Captures the dashboard at projector size with headless Chrome, for slides
# and for the fallback deck. Needs `make dashboard` running.
#
#   hack/screenshot.sh NAME [light|dark]     writes docs/img/NAME.png
#   OUT=some/path.png hack/screenshot.sh x   writes to OUT instead
set -euo pipefail
cd "$(dirname "$0")/.."

name="${1:?usage: $0 NAME [light|dark]}"
theme="${2:-light}"
port="${PORT:-8080}"
chrome="${CHROME:-/Applications/Google Chrome.app/Contents/MacOS/Google Chrome}"
out="${OUT:-docs/img/${name}.png}"

[[ -x "$chrome" ]] || { echo "Chrome not found at $chrome (set CHROME)" >&2; exit 1; }
curl -fsS -o /dev/null "http://localhost:${port}/healthz" \
  || { echo "dashboard not reachable on port ${port}: run 'make dashboard' first" >&2; exit 1; }

mkdir -p "$(dirname "$out")"
[[ "$out" == /* ]] || out="$PWD/$out"
profile="$(mktemp -d)"
trap 'rm -rf "$profile"' EXIT

"$chrome" --headless=new --disable-gpu --hide-scrollbars --no-first-run \
  --user-data-dir="$profile" \
  --window-size=1600,900 \
  --virtual-time-budget=5000 \
  --screenshot="$out" \
  "http://localhost:${port}/?theme=${theme}" >/dev/null 2>&1

echo "${out#"$PWD"/}"
