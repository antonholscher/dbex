#!/usr/bin/env bash
# Helpers for driving dbex inside tmux (used for screenshots / smoke tests).
#   scripts/tui.sh start <name> <args...>   start dbex in a 120x34 tmux session
#   scripts/tui.sh keys <name> <keys...>    send tmux keys
#   scripts/tui.sh shot <name> <out.png>    capture the pane to a PNG
#   scripts/tui.sh stop <name>
set -euo pipefail
cmd=$1; name=$2; shift 2
cd "$(dirname "$0")/.."
case $cmd in
  start)
    tmux kill-session -t "$name" 2>/dev/null || true
    tmux -f /dev/null new-session -d -s "$name" -x "${COLS:-120}" -y "${ROWS:-34}" \
      "env COLORTERM=truecolor TERM=xterm-256color ./bin/dbex $(printf '%q ' "$@"); sleep 600"
    tmux set -t "$name" -g default-terminal xterm-256color >/dev/null
    tmux set -t "$name" -ga terminal-overrides ',*:Tc' >/dev/null
    sleep "${WAIT:-1}";;
  keys) tmux send-keys -t "$name" "$@"; sleep "${WAIT:-0.4}";;
  text) tmux send-keys -t "$name" -l "$*"; sleep "${WAIT:-0.4}";;
  cap) tmux capture-pane -t "$name" -p -e;;
  shot)
    tmux capture-pane -t "$name" -p -e > "/tmp/$name.ansi"
    node scripts/ansi2png.js "/tmp/$name.ansi" "$1" "${TITLE:-dbex}";;
  stop) tmux kill-session -t "$name";;
esac
