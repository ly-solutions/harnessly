#!/usr/bin/env bash
set -euo pipefail

app=$1
proof=$2
expected=$3
mkdir -p "$proof" "$HOME/Applications"
app_path="$HOME/Applications/Harnessly.app"
if [ "$app" != "$app_path" ]; then ditto "$app" "$app_path"; fi
codesign --verify --deep --strict "$app_path"
binary="$app_path/Contents/MacOS/harnessly-cef"
if pgrep -fx "$binary"; then
  echo 'Previous app process still running' >&2
  exit 1
fi

sudo -n /usr/bin/log stream --style compact --level debug --predicate \
  '((process == "nehelper" OR process == "UserEventAgent") AND (eventMessage CONTAINS[c] "local network" OR eventMessage CONTAINS[c] "ru.harnessly.desktop")) OR (process == "kernel" AND eventMessage CONTAINS "NECP")' \
  > "$proof/policy.log" 2>&1 &
logger=$!
wrapper=''
pid=''
trap 'if [ -n "$pid" ]; then kill "$pid" 2>/dev/null || true; fi
      if [ -n "$wrapper" ]; then kill "$wrapper" 2>/dev/null || true; fi
      sudo -n kill "$logger" 2>/dev/null || true' EXIT
xcrun swiftc -O "$(dirname "$0")/../../../tools/desktop-bench/window-probe.swift" -o "$proof/window-probe"

args=(--env "HARNESSLY_CEF_HOME=$proof/profile")
if [ "$expected" = absent ]; then args+=(--env HARNESSLY_CEF_TEST_NO_MEDIA_ROUTER=1); fi
open -n -W -a "$app_path" --stdout "$proof/app.stdout" --stderr "$proof/app.stderr" "${args[@]}" &
wrapper=$!
for _ in {1..100}; do
  pid=$(pgrep -fx "$binary" || true)
  [ -z "$pid" ] || break
  sleep .1
done
test -n "$pid"
"$proof/window-probe" "$pid"
sleep 15
/usr/sbin/screencapture -x "$proof/picker.png"
kill -0 "$logger"
grep -qF 'Filtering the log data' "$proof/policy.log"

if grep -F "Got local network blocked notification: pid: $pid," "$proof/policy.log"; then
  echo 'The idle picker triggered local network access.'
  test "$expected" != absent
else
  echo 'There was no local network block during 15 seconds with the picker visible.'
fi
