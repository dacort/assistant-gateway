#!/bin/bash
# Builds, bundles and signs the app into mac/build/.
#   mac/build.sh                          # ad hoc signature
#   SIGN_IDENTITY="Apple Development" mac/build.sh
# With an ad hoc signature macOS sees every build as a new app, so it asks
# again for the Notes folder and the Keychain item. A real identity avoids that.
set -euo pipefail
cd "$(dirname "$0")"
app="build/Assistant Gateway.app"
swift build -c release --product AssistantGateway
# macOS kills a running app whose signed file is overwritten, so make new files.
rm -rf "$app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
cp "$(swift build -c release --show-bin-path)/AssistantGateway" "$app/Contents/MacOS/AssistantGateway"
cp Support/Info.plist "$app/Contents/Info.plist"
codesign --force --options runtime --sign "${SIGN_IDENTITY:--}" --entitlements Support/App.entitlements "$app"
codesign --verify --strict "$app"
echo "Built: $PWD/$app"
