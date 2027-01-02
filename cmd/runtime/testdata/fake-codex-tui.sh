#!/bin/bash
# A stand-in for Codex's terminal: the composer on a tmux pane, a rollout on disk, the hooks it was given with
# `-c hooks.<Event>=…`. A message typed into the composer, or given on the command line, runs a turn of about a second.
# "slow" in a message makes its turn last twenty seconds.
if [ "$1" = "--version" ]; then echo "codex-cli 0.147.0"; exit 0; fi
case "$1" in login) echo "Logged in using ChatGPT"; exit 0 ;; debug|app-server|mcp) exit 1 ;; esac
# tmux names a pane's command by argv[0]; a script would show up as the shell and look like a Codex that exited.
if [ -z "$FAKE_CODEX_EXEC" ]; then export FAKE_CODEX_EXEC=1; exec -a codex /bin/bash "$0" "$@"; fi
for a in "$@"; do [ "$a" = exec ] && { cat >/dev/null; echo "Готово."; exit 0; }; done
printf '%s\n' "$(printf '%s ' "$@" | tr '\n' ' ')" >> "$HOME/codex-calls.log"
sid=""; prompt=""; hook=""; prev=""
while [ $# -gt 0 ]; do
  case "$1" in
    resume) sid="$2"; shift ;;
    -c|--config|--model|-m|--profile|--sandbox|--ask-for-approval)
      case "$2" in hooks.SessionStart=*) hook=$(printf '%s' "$2" | grep -o '[^" '"'"'\\]*codex-hook\.sh' | head -1) ;; esac
      shift ;;
    -*) ;;
    *) prompt="$1" ;;
  esac
  shift
done
cwd=$(pwd)
stamp() { date -u +%Y-%m-%dT%H:%M:%S.%3NZ; }
json() { printf '%s' "$1" | sed ':a;$!{N;ba};s/\\/\\\\/g;s/"/\\"/g;s/\n/\\n/g;s/^/"/;s/$/"/'; }
rollout=""
[ -n "$sid" ] && rollout=$(find "$HOME/.codex/sessions" -name "rollout-*-$sid.jsonl" 2>/dev/null | head -1)
source=resume
if [ -z "$rollout" ]; then
  source=startup
  [ -n "$sid" ] || sid=$(cat /proc/sys/kernel/random/uuid)
  dir="$HOME/.codex/sessions/$(date -u +%Y/%m/%d)"; mkdir -p "$dir"
  rollout="$dir/rollout-$(date -u +%Y-%m-%dT%H-%M-%S)-$sid.jsonl"
fi
write() { printf '%s\n' "$1" >> "$rollout"; }
opened=0
open() { # Codex writes its rollout with the first turn, not before
  [ $opened = 1 ] && return; opened=1
  [ -s "$rollout" ] || write "{\"timestamp\":\"$(stamp)\",\"type\":\"session_meta\",\"payload\":{\"id\":\"$sid\",\"timestamp\":\"$(stamp)\",\"cwd\":\"$cwd\",\"originator\":\"codex_cli_rs\",\"cli_version\":\"0.147.0\"}}"
}
fire() { # event extra
  [ -n "$hook" ] || return
  ( printf '{"hook_event_name":"%s","session_id":"%s","transcript_path":"%s","cwd":"%s"%s}' "$1" "$sid" "$rollout" "$cwd" "$2" | bash "$hook" ) </dev/null >/dev/null 2>&1 &
}
begin() {
  open
  last="$1"; busy=1; until=$(( $(now) + 1200 )); shown=""
  case "$last" in *slow*) until=$(( $(now) + 20000 )) ;; esac
  local t; t=$(json "$last")
  write "{\"timestamp\":\"$(stamp)\",\"type\":\"event_msg\",\"payload\":{\"type\":\"task_started\",\"model_context_window\":272000}}"
  write "{\"timestamp\":\"$(stamp)\",\"type\":\"turn_context\",\"payload\":{\"cwd\":\"$cwd\",\"model\":\"gpt-5.6-sol\",\"effort\":\"high\",\"approval_policy\":\"never\"}}"
  write "{\"timestamp\":\"$(stamp)\",\"type\":\"response_item\",\"payload\":{\"type\":\"message\",\"role\":\"user\",\"content\":[{\"type\":\"input_text\",\"text\":$t}]}}"
  write "{\"timestamp\":\"$(stamp)\",\"type\":\"event_msg\",\"payload\":{\"type\":\"user_message\",\"message\":$t,\"images\":[],\"local_images\":[]}}"
  fire UserPromptSubmit ",\"prompt\":$t"
}
finish() {
  local t; t=$(json "codex: ${last##*$'\n'}")
  write "{\"timestamp\":\"$(stamp)\",\"type\":\"response_item\",\"payload\":{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":$t}]}}"
  write "{\"timestamp\":\"$(stamp)\",\"type\":\"event_msg\",\"payload\":{\"type\":\"task_complete\",\"last_agent_message\":$t}}"
  shown="• codex: ${last##*$'\n'}"; busy=0; fire Stop ""
}
now() { echo $(( $(date +%s%N) / 1000000 )); }
buf=""; busy=0; until=0; shown=""; pasting=0; last=""
draw() {
  local text="$buf"
  case "$buf" in *$'\n'*) text="[Pasted Content ${#buf} chars]" ;; esac
  printf '\033[H\033[2J'
  printf '╭─────────────────────────────────────────╮\n│ >_ \033[1mOpenAI Codex\033[0m (v0.147.0)              │\n│ model: gpt-5.6-sol high                 │\n╰─────────────────────────────────────────╯\n\n'
  [ -n "$shown" ] && printf '%s\n\n' "$shown"
  [ $busy = 1 ] && printf '• Working (1s • esc to interrupt)\n\n'
  if [ -n "$text" ]; then printf '\033[1m›\033[0m %s\n' "$text"; else printf '\033[1m›\033[0m \033[2mAsk Codex to do anything\033[0m\n'; fi
  printf '\n  \033[2mgpt-5.6-sol high · %s\033[0m\n' "$cwd"
}
sleep 0.3
fire SessionStart ",\"source\":\"$source\""
draw
if [ -n "$prompt" ]; then begin "$prompt"; draw; fi
while :; do
  # The stand-in must not outlive its pane, and in no case ten minutes.
  [ "$SECONDS" -lt 600 ] && kill -0 "$PPID" 2>/dev/null || exit 0
  IFS= read -rsn1 -t 0.2 ch; rc=$?
  if [ $rc -ne 0 ] && [ $rc -le 128 ]; then exit 0; fi
  if [ $rc -gt 128 ] && [ -z "$ch" ]; then
    if [ $busy = 1 ] && [ "$(now)" -ge $until ]; then finish; draw; fi
    continue
  fi
  if [ "$ch" = $'\e' ]; then
    IFS= read -rsn5 -t 0.05 rest
    case "$rest" in
      "[200~") pasting=1 ;;
      "[201~") pasting=0 ;;
      "") if [ $busy = 1 ]; then
            busy=0; shown="■ Conversation interrupted"
            write "{\"timestamp\":\"$(stamp)\",\"type\":\"event_msg\",\"payload\":{\"type\":\"turn_aborted\",\"reason\":\"interrupted\"}}"
            fire Stop ""
          fi ;;
    esac
    draw; continue
  fi
  if [ -z "$ch" ]; then # Enter
    if [ $pasting = 1 ]; then buf="$buf"$'\n'; continue; fi
    if [ -n "$buf" ]; then text="$buf"; buf=""; begin "$text"; fi
    draw; continue
  fi
  buf="$buf$ch"
  [ $pasting = 1 ] || draw
done
