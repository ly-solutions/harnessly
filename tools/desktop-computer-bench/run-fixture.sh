#!/usr/bin/env bash
# On an authorized macOS runner, use the actual Rust MCP transport and Swift computer-use engine.
set -euo pipefail

root=$(git rev-parse --show-toplevel)
src="$root/native/agent"
bench="$root/tools/desktop-computer-bench"
arch=$(uname -m)
case "$arch" in
  arm64) target=aarch64-apple-darwin ;;
  x86_64) target=x86_64-apple-darwin ;;
  *) exit 2 ;;
esac
target_dir=${CARGO_TARGET_DIR:-"$src/target"}
state=$(mktemp -d "${RUNNER_TEMP:-/tmp}/computer-fixture.XXXXXX")
fixture_pid=
cleanup() {
  if [ -n "$fixture_pid" ]; then
    kill -TERM "$fixture_pid" 2>/dev/null || true
    wait "$fixture_pid" 2>/dev/null || true
  fi
  rm -rf "$state"
}
trap cleanup EXIT

fixture="$state/fixture"
swiftc -target "$arch-apple-macosx14.0" -swift-version 5 -parse-as-library \
  -import-objc-header "$src/Agent-Bridging-Header.h" \
  "$bench/ComputerMCPFixture.swift" "$src"/Computer*.swift "$src/ScreenShield.swift" "$src/FolderBookmarks.swift" \
  "$target_dir/$target/release/libharnessly_agent.a" \
  -framework AppKit -framework Security -framework CoreGraphics -framework SystemConfiguration \
  -framework ApplicationServices -framework Carbon -framework IOKit -framework ScreenCaptureKit \
  -o "$fixture"
workspace=$(uuidgen | tr '[:upper:]' '[:lower:]')
"$fixture" --serve "$state/agent" "$workspace" &
fixture_pid=$!
for _ in $(seq 1 100); do
  if [ -f "$state/agent/ready" ]; then break; fi
  if ! kill -0 "$fixture_pid" 2>/dev/null; then
    result=0
    wait "$fixture_pid" || result=$?
    if [ "$result" = 77 ]; then exit 0; fi
    test "$result" -ne 0
    exit "$result"
  fi
  sleep 0.1
done
test -f "$state/agent/ready"
python3 "$bench/bench.py" --out "$1" -- \
  "$fixture" --mcp "$state/agent" "$workspace"
