#!/bin/sh
# Builds the harness as a sandboxed, signed app. Usage: make-app.sh [codesign identity, default ad-hoc]
set -e
cd "$(dirname "$0")/.."
swift build --product browserkit-harness
swift build --product browserkit-fixtures
app=.build/Harness.app
rm -rf "$app"
mkdir -p "$app/Contents/MacOS"
cp .build/debug/browserkit-harness "$app/Contents/MacOS/"
cp Harness/Info.plist "$app/Contents/"
codesign --force --options runtime --entitlements Harness/Harness.entitlements --sign "${1:--}" "$app"
echo "$app"
