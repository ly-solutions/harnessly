#!/usr/bin/env bash
set -euo pipefail

app=$1
proof=$2
mkdir -p "$proof" "$HOME/Applications"
app_path="$HOME/Applications/Harnessly.app"
ditto "$app" "$app_path"
codesign --verify --deep --strict "$app_path"
binary="$app_path/Contents/MacOS/harnessly-cef"

sudo -n /usr/bin/log stream --style compact --level debug --predicate \
  '(process == "UserEventAgent" AND eventMessage CONTAINS[c] "local network blocked notification") OR (process == "nehelper" AND eventMessage CONTAINS[c] "prompting for Harnessly")' \
  > "$proof/policy.log" 2>&1 &
logger=$!
wrapper=''
pid=''
trap 'if [ -n "$pid" ]; then kill "$pid" 2>/dev/null || true; fi
      if [ -n "$wrapper" ]; then kill "$wrapper" 2>/dev/null || true; fi
      sudo -n kill "$logger" 2>/dev/null || true' EXIT
xcrun swiftc -O "$(dirname "$0")/../../../tools/desktop-bench/window-probe.swift" -o "$proof/window-probe"

/usr/bin/open -n -W -a "$app_path" --stdout "$proof/app.stdout" --stderr "$proof/app.stderr" \
  --env "HARNESSLY_CEF_HOME=$proof/profile" &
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
kill -0 "$pid"
kill -0 "$logger"
grep -qF 'Filtering the log data' "$proof/policy.log"

if grep -E "Got local network blocked notification: pid: $pid,|prompting for Harnessly" "$proof/policy.log"; then
  echo 'The idle picker triggered local network access.' >&2
  exit 1
fi
echo 'There was no local network block during 15 seconds with the picker visible.'
