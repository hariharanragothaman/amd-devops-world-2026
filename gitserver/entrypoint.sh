#!/bin/sh
# Creates the repository from /seed on first start, then serves it.
set -eu

if [ ! -d "$REPO" ]; then
  git init -q --bare "$REPO"
  work="$(mktemp -d)"
  git clone -q "$REPO" "$work" 2>/dev/null
  cp -R /seed/. "$work"/
  git -C "$work" add -A
  git -C "$work" commit -q -m "initial flags"
  git -C "$work" push -q origin HEAD:main
  rm -rf "$work"
  echo "created $REPO at $(git -C "$REPO" rev-parse --short main)"
fi

# No --enable=receive-pack: nobody can push over the network. Commits are
# made inside this pod with set-flag, standing in for a merged pull
# request.
exec git daemon --reuseaddr --export-all --base-path="$(dirname "$REPO")" \
  --listen=0.0.0.0 --port=9418 --log-destination=stderr "$(dirname "$REPO")"
