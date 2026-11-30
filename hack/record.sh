#!/usr/bin/env bash
# Records the dashboard through a full rehearsal as a steppable, offline
# fallback: frames in docs/fallback/frames/ and a manifest the player in
# docs/fallback/index.html reads. Open that file in a browser to play it.
#
# It captures the dashboard only, not your terminal. Needs `make dashboard`
# running.
set -euo pipefail
cd "$(dirname "$0")/.."

frames_dir=docs/fallback/frames
manifest=docs/fallback/frames.js
beat_file="$(mktemp)"
stop_file="$(mktemp)"
trap 'rm -f "$beat_file" "$stop_file"' EXIT

rm -rf "$frames_dir"
mkdir -p "$frames_dir"
echo "Starting" > "$beat_file"

capture() {
  local n=0 start=$SECONDS file
  echo "window.FRAMES = [" > "$manifest"
  while [[ -e "$stop_file" ]]; do
    file="$(printf 'frame-%04d.png' "$n")"
    if OUT="$frames_dir/$file" hack/screenshot.sh frame light >/dev/null 2>&1; then
      printf '  {file: "frames/%s", t: %d, beat: "%s"},\n' "$file" $(( SECONDS - start )) "$(cat "$beat_file")" >> "$manifest"
      n=$(( n + 1 ))
    fi
  done
  echo "];" >> "$manifest"
  echo "$n"
}

count_file="$(mktemp)"
capture > "$count_file" &
capture_pid=$!

status=0
BEAT_FILE="$beat_file" HOLD="${HOLD:-8}" hack/rehearse.sh || status=$?

# Keep rolling a little longer so the backlog is seen draining.
echo "Recovered: findings resolved, backlog draining" > "$beat_file"
sleep 10
rm -f "$stop_file"
wait "$capture_pid"

echo
echo "captured $(cat "$count_file") frames into $frames_dir"
rm -f "$count_file"
echo "play it: open docs/fallback/index.html"
exit "$status"
