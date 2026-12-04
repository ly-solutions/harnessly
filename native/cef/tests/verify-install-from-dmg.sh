#!/bin/bash
set -euo pipefail

app="$1"
work="$2"
mkdir -p "$work/payload" "$work/mount"
mount="$work/mount"
image="$work/Harnessly-install.dmg"

cleanup() {
  local result=$?
  if [ "$result" -ne 0 ] && [ -f "$work/app.stderr" ]; then
    tail -40 "$work/app.stderr" >&2
  fi
  if [ -e "$mount/Harnessly.app" ]; then
    hdiutil detach "$mount" -quiet || true
  fi
  if [ -e "$work/payload/Harnessly.app" ]; then
    mv "$work/payload/Harnessly.app" "$app"
  fi
}
trap cleanup EXIT

mv "$app" "$work/payload/Harnessly.app"
hdiutil create -quiet -volname Harnessly -srcfolder "$work/payload" -format UDZO "$image"
hdiutil attach -quiet -readonly -nobrowse -mountpoint "$mount" "$image"
codesign --verify --deep --strict "$mount/Harnessly.app"
service="gui/$(id -u)/ru.harnessly.desktop.agent"
if launchctl print "$service" >/dev/null 2>&1; then
  echo "The install test requires a fresh Agent registration"
  exit 1
fi

: > "$work/app.stdout"
: > "$work/app.stderr"
/usr/bin/open -n -W -a "$mount/Harnessly.app" \
  --stdout "$work/app.stdout" --stderr "$work/app.stderr" \
  --env "HARNESSLY_CEF_HOME=$work/profile" \
  --env "HARNESSLY_CEF_INSTALL_SMOKE=$work/prompt.json"

jq -e '.prompt == "Переместите Harnessly в Программы" and
       .buttons == ["Переместить в Программы и перезапустить", "Позже"]' "$work/prompt.json"
if launchctl print "$service" >/dev/null 2>&1; then
  echo "The disk image launch unexpectedly registered the Agent"
  exit 1
fi
echo "The signed app offered to move out of the mounted disk image before registering the Agent."
