#!/usr/bin/env bash
# Package the already signed release, preserving its nested CEF and Agent signatures.
set -euo pipefail

app=$1
dmg=$2

test -d "$app/Contents/Frameworks/Chromium Embedded Framework.framework"
codesign --verify --deep --strict --verbose=2 "$app"
plutil -lint "$app/Contents/Library/LaunchAgents/ru.harnessly.desktop.agent.plist"
agent="$app/Contents/MacOS/Harnessly Agent"
codesign --verify --strict -R '=identifier = "ru.harnessly.desktop.agent"' "$agent"
[ "$("$agent" --version)" = "Harnessly Agent XPC 1" ]

"$(dirname "$0")/build-dmg-macos.sh" "$app" "$dmg"
