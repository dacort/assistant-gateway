#!/usr/bin/env bash
# Runs the end-to-end suite from a clean checkout: installs the test runner
# and its browser on first use, builds the gateway, runs every test.
#   e2e/run.sh                      # everything
#   e2e/run.sh tests/household.spec.ts
#   HEADED=1 e2e/run.sh -g passkey  # watch it in a browser window
set -euo pipefail
cd "$(dirname "$0")"
if [ ! -d node_modules ]; then
  npm ci --no-audit --no-fund
fi
if [ -z "${PLAYWRIGHT_BROWSERS_PATH:-}" ] && [ -z "${CI:-}" ]; then
  npx playwright install chromium >/dev/null
fi
exec npx playwright test "$@"
