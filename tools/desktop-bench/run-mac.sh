#!/usr/bin/env bash
# Desktop bench on an Apple Silicon Mac: a local runtime with the fake agent, a proxy that signs the shells
# in, then Tauri and Electron without a chat and with one, then the CEF helper prototype. Results land in $OUT.
# Needs: RUNTIME_BIN (built with -tags webui), CLI_BIN (cmd/harnessly), AUTHPROXY_BIN, CDPHOST_BIN, TAURI_APP,
# ELECTRON_APP, CEF_APP; tmux; python3 with pyobjc-framework-Quartz; web/node_modules with Playwright's Chromium.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
repo=$(cd "$here/../.." && pwd)
out=${OUT:-$repo/bench-out}
runs=${RUNS:-5}
mkdir -p "$out"
root=$(mktemp -d)
home=$root/home bin=$root/home/bin project=$root/home/project
mkdir -p "$bin" "$project" "$root/tmux" "$home/.claude" "$home/.codex"
cp "$repo/web/e2e/fixtures/claude" "$repo/web/e2e/fixtures/codex" "$bin/"
cp "$CLI_BIN" "$bin/$(basename "$CLI_BIN")"
chmod +x "$bin"/*
echo '# demo project' > "$project/README.md"
port=18022 proxy=18122 page=18731

env -i HOME="$home" USER=agent LOGNAME=agent SHELL=/bin/bash LANG=en_US.UTF-8 TERM=xterm-256color \
  TMUX_TMPDIR="$root/tmux" PATH="$bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin" \
  RUNTIME_GATE_LISTEN=127.0.0.1:$port RUNTIME_GATE_UPSTREAM= RUNTIME_APP_BASE_PATH=/ AGENT_DATA_DIR="$home/.agentdata" \
  RUNTIME_TMUX_SOCKET=hs-bench RUNTIME_WORKSPACE_DIR="$project" RUNTIME_FIRST_WORKSPACE_NAME=Demo \
  RUNTIME_CLAUDE_LAUNCHER="$bin/claude" RUNTIME_LOCALE=en RUNTIME_UPDATE_CHECK=0 RUNTIME_BROWSER=off \
  "$RUNTIME_BIN" > "$out/runtime.log" 2>&1 &
for _ in $(seq 1 60); do curl -fsS "127.0.0.1:$port/api/health" > /dev/null && break; sleep 1; done

# The seed imports @playwright/test, which resolves next to the script: run a copy from web/.
cp "$here/seed.mjs" "$repo/web/.bench-seed.mjs"
(cd "$repo/web" && node .bench-seed.mjs setup "http://127.0.0.1:$port" "$out/state.json")
"$AUTHPROXY_BIN" -upstream "http://127.0.0.1:$port" -listen "127.0.0.1:$proxy" -cookie "$out/state.json.cookie" \
  -log "$out/requests.log" > "$out/proxy.log" 2>&1 &
for _ in $(seq 1 30); do curl -fsS "127.0.0.1:$proxy/api/health" > /dev/null && break; sleep 1; done

shell() { # name app url-path scenario
  python3 "$here/bench.py" shell --name "$1" --app "$2" --url "http://127.0.0.1:$proxy$3" \
    --requests "$out/requests.log" --runs "$runs" --out "$out/$1-$4.json" || echo "$1 $4 failed"
}
shell tauri "$TAURI_APP" "" idle
shell electron "$ELECTRON_APP" "" idle

(cd "$repo/web" && node .bench-seed.mjs chat "http://127.0.0.1:$port" "$out/state.json")
chat=$(cat "$out/state.json.chat")
shell tauri "$TAURI_APP" "$chat" chat
shell electron "$ELECTRON_APP" "$chat" chat

python3 -m http.server "$page" --bind 127.0.0.1 --directory "$here" > "$out/page.log" 2>&1 &
sleep 1
python3 "$here/bench.py" cef --app "$CEF_APP" --page "http://127.0.0.1:$page/click-page.html" \
  --chat "http://127.0.0.1:$proxy$chat" --cdphost "$CDPHOST_BIN" --client "$here/mcp_chrome.py" --out "$out/cef.json" ||
  echo "cef failed"

python3 "$here/bench.py" report "$out" | tee "$out/results.md"
# The session is the bench's own throwaway one, but it stays out of the uploaded files.
rm -f "$out/state.json" "$out/state.json.cookie"
