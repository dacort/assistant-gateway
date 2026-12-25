#!/bin/sh
# Builds once, then runs every test in its own process, a few at a time. `swift test` gives the same
# results one after another. Usage: run-tests.sh [pattern]
cd "$(dirname "$0")" || exit 1
swift build --build-tests >.build/build.log 2>&1 || { grep -E "error" .build/build.log | sort -u; exit 1; }
bundle=$(find -L .build/debug -maxdepth 1 -name '*.xctest' | head -1)
logs=$(mktemp -d); trap 'rm -rf "$logs"' EXIT
swift test list --skip-build 2>/dev/null | grep -E "${1:-.}" | grep / >"$logs/list"
# A stuck test is stopped after 90 seconds and counts as failed.
xargs -P "${JOBS:-5}" -I{} sh -c '
  log="$2/$(echo "$1" | tr / .).log"
  xcrun xctest -XCTest "$1" "$3" >"$log" 2>&1 & pid=$!
  ( sleep 90; kill $pid ) >/dev/null 2>&1 & guard=$!
  wait $pid; code=$?; pkill -P $guard; kill $guard 2>/dev/null
  if [ $code -eq 0 ]; then echo "ok    $1"; else echo "FAIL  $1 ($code)"; grep -E "error:|Fatal" "$log" | cut -c1-900; fi
' _ {} "$logs" "$bundle" <"$logs/list" | tee "$logs/out"
echo "$(grep -c "^ok" "$logs/out") passed, $(grep -c "^FAIL" "$logs/out") failed, $(wc -l <"$logs/list" | tr -d " ") in all"
! grep -q "^FAIL" "$logs/out" && [ "$(grep -c "^ok" "$logs/out")" = "$(wc -l <"$logs/list" | tr -d " ")" ]
