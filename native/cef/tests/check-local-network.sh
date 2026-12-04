#!/usr/bin/env bash
set -euo pipefail

app=$1
proof=$2
expected=${3:-absent}
mkdir -p "$proof" "$HOME/Applications"
app_path="$HOME/Applications/Harnessly.app"
ditto "$app" "$app_path"
codesign --verify --deep --strict "$app_path"
binary="$app_path/Contents/MacOS/harnessly-cef"

capture_sockets() {
  local members
  members=$(ps -axww -o pid=,ppid=,command= | awk -v seed="$pid" -v agent="$app_path/Contents/MacOS/Harnessly Agent" '
    {
      process = $1
      parent[process] = $2
      sub(/^[[:space:]]*[0-9]+[[:space:]]+[0-9]+[[:space:]]+/, "")
      if (index($0, agent) == 1) included[process] = 1
    }
    END {
      included[seed] = 1
      do {
        changed = 0
        for (child in parent) if (!included[child] && included[parent[child]]) {
          included[child] = 1
          changed = 1
        }
      } while (changed)
      for (process in included) if (included[process]) {
        printf "%s%s", separator, process
        separator = ","
      }
    }')
  {
    date -u '+%FT%TZ'
    echo "Processes: $members"
    echo 'TCP listeners'
    /usr/sbin/lsof -nP -a -p "$members" -iTCP -sTCP:LISTEN || true
    echo 'UDP sockets'
    /usr/sbin/lsof -nP -a -p "$members" -iUDP || true
  } >> "$proof/sockets.log" 2>&1
}

sudo -n /usr/bin/log stream --style compact --level debug --predicate \
  '(process == "UserEventAgent" AND eventMessage CONTAINS[c] "local network blocked notification") OR (process == "nehelper" AND eventMessage CONTAINS[c] "prompting for Harnessly")' \
  > "$proof/policy.log" 2>&1 &
logger=$!
network_logger=''
wrapper=''
pid=''
trap 'if [ -n "$pid" ]; then kill "$pid" 2>/dev/null || true; fi
      if [ -n "$wrapper" ]; then kill "$wrapper" 2>/dev/null || true; fi
      if [ -n "$network_logger" ]; then sudo -n kill "$network_logger" 2>/dev/null || true; fi
      sudo -n kill "$logger" 2>/dev/null || true' EXIT
xcrun swiftc -O "$(dirname "$0")/../../../tools/desktop-bench/window-probe.swift" -o "$proof/window-probe"

startup=(--env "HARNESSLY_CEF_HOME=$proof/profile")
seconds=15
if [ "${HARNESSLY_CEF_RECORD_STARTUP_NETLOG:-}" = 1 ]; then
  startup+=(--env "HARNESSLY_CEF_TEST_STARTUP_NETLOG=$proof/startup-netlog.json")
  startup+=(--env "HARNESSLY_CEF_REPORT_FEATURE_FLAGS=1")
  if [ "${HARNESSLY_CEF_TEST_SYSTEM_DNS:-}" = 1 ]; then
    startup+=(--env "HARNESSLY_CEF_TEST_SYSTEM_DNS=1")
  fi
  seconds=25
  /sbin/route -n get -inet6 2001:4860:4860::8888 > "$proof/ipv6-route.log" 2>&1 || true
  sudo -n /usr/bin/log stream --style compact --level debug --predicate \
    '(process == "nehelper" OR process == "networkd") AND (eventMessage CONTAINS[c] "Harnessly" OR eventMessage CONTAINS[c] "local network" OR eventMessage CONTAINS[c] "2001:4860:4860::8888" OR eventMessage CONTAINS[c] ":53" OR eventMessage CONTAINS[c] "port 53")' \
    > "$proof/networkd.log" 2>&1 &
  network_logger=$!
fi
/usr/bin/open -n -W -a "$app_path" --stdout "$proof/app.stdout" --stderr "$proof/app.stderr" \
  "${startup[@]}" &
wrapper=$!
for _ in {1..100}; do
  pid=$(pgrep -fx "$binary" || true)
  [ -z "$pid" ] || break
  sleep .1
done
test -n "$pid"
capture_sockets
"$proof/window-probe" "$pid"
capture_sockets
sleep "$seconds"
capture_sockets
/usr/sbin/screencapture -x "$proof/picker.png"
kill -0 "$pid"
kill -0 "$logger"
grep -qF 'Filtering the log data' "$proof/policy.log"

if [ -n "$network_logger" ]; then
  kill -0 "$network_logger"
  python3 -m json.tool "$proof/startup-netlog.json" >/dev/null
fi

if grep -E '^[0-9]{4}-[0-9]{2}-[0-9]{2} .*nehelper.*prompting for Harnessly' "$proof/policy.log"; then
  printf '1\n' > "$proof/prompt-count"
  echo 'The idle picker triggered local network access.'
  test "$expected" = observe
else
  printf '0\n' > "$proof/prompt-count"
  echo "There was no local network block during $seconds seconds with the picker visible."
fi
