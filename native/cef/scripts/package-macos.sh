#!/usr/bin/env bash
# Package the release bundle with its background agent and preserve nested CEF signatures.
set -euo pipefail

app=$1
dmg=${2:-}
root=$(cd "$(dirname "$0")/../../.." && pwd)
test -d "$app/Contents/Frameworks/Chromium Embedded Framework.framework"
"$root/native/agent/build-macos.sh" "$app"
codesign --force --sign - --timestamp=none --preserve-metadata=entitlements,flags "$app"
codesign --verify --deep --strict --verbose=2 "$app"
plutil -lint "$app/Contents/Library/LaunchAgents/ru.harnessly.desktop.agent.plist"
[ "$("$app/Contents/MacOS/Harnessly Agent" --version)" = "Harnessly Agent XPC 1" ]

if [ -z "$dmg" ]; then exit 0; fi

staging=$(mktemp -d)
image="$staging/image"
mount="$staging/mount"
mounted=
cleanup() {
  if [ -n "$mounted" ]; then hdiutil detach "$mount" -quiet || return; fi
  rm -rf "$staging"
}
trap cleanup EXIT

mkdir "$image" "$mount"
ditto "$app" "$image/Harnessly.app"
ln -s /Applications "$image/Applications"
hdiutil create -quiet -volname Harnessly -srcfolder "$image" -format UDZO -o "$dmg"
codesign --sign - --timestamp=none "$dmg"
codesign --verify --verbose=2 "$dmg"

hdiutil attach -quiet -readonly -nobrowse -mountpoint "$mount" "$dmg"
mounted=1
ditto "$mount/Harnessly.app" "$staging/Harnessly.app"
codesign --verify --deep --strict --verbose=2 "$staging/Harnessly.app"
python3 - "$staging/Harnessly.app/Contents/Info.plist" <<'PYTHON'
import plistlib
import sys

with open(sys.argv[1], "rb") as f:
    url_types = plistlib.load(f).get("CFBundleURLTypes", [])
assert any("harnessly" in url_type.get("CFBundleURLSchemes", []) for url_type in url_types)
PYTHON
