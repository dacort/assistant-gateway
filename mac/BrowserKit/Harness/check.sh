#!/bin/sh
# Runs the sandboxed app against local pages: check.sh [--paste]. Build it first with make-app.sh.
# --paste brings the window to the front for a moment and borrows the clipboard, which it puts back.
cd "$(dirname "$0")/.." || exit 1
app=.build/Harness.app/Contents/MacOS/browserkit-harness
ports=$(mktemp)
.build/debug/browserkit-fixtures >"$ports" & server=$!
trap 'kill $server; rm -f "$ports"' EXIT
while [ ! -s "$ports" ]; do sleep 0.1; done
port=$(cut -d' ' -f1 "$ports")
if [ "$1" = "--paste" ]; then "$app" paste "$port"; exit; fi
"$app" check "$port" && "$app" kept "$port"
