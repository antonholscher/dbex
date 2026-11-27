#!/usr/bin/env bash
# Regenerates the README screenshots in docs/ from the SQLite playground.
# Requires tmux, node and Playwright (with Chromium).
set -euo pipefail
cd "$(dirname "$0")/.."
make -s build
mkdir -p docs
t=scripts/tui.sh
export SCALE=2 COLS=120 ROWS=32

$t start s playground/shop.db
$t shot s docs/welcome.png

# Fuzzy finder over an open table.
$t keys s C-p; $t text s users; $t keys s Enter
$t keys s C-p; $t text s ord
$t shot s docs/finder.png

# Orders sorted by total, descending.
$t keys s Enter
$t keys s '$' s s
$t shot s docs/table.png

# WHERE prompt on users, in a second tab.
$t keys s C-t; $t text s users; $t keys s Enter
$t keys s C-g; $t text s "plan IN ('pro', 'team') AND country = 'SE'"
$t shot s docs/filter.png
$t keys s Enter
$t shot s docs/filtered.png

# Record view of a wide row.
$t keys s C-t; $t text s reviews; $t keys s Enter
$t keys s j j l l l l l Enter
$t shot s docs/record.png

# Foreign-key join finder.
$t keys s C-w C-t; $t text s orders; $t keys s Enter
$t keys s J
$t shot s docs/join.png
$t keys s Escape

# Quick search.
$t keys s C-w C-t; $t text s users; $t keys s Enter
$t keys s /; $t text s berg; $t keys s Enter; $t keys s n
$t shot s docs/search.png

# SQL editor with a join, then its result.
$t keys s C-w C-t Escape
$t keys s C-e
$t text s "SELECT u.name, u.country, count(o.id) AS orders, sum(o.total) AS revenue"; $t keys s Enter
$t text s "FROM users u"; $t keys s Enter
$t text s "JOIN orders o ON o.user_"; $t keys s Tab; $t text s " = u.id"; $t keys s Enter
$t text s "WHERE o.st"; $t keys s Tab; $t text s " = 'delivered'"; $t keys s Enter
$t text s "GROUP BY u.id ORDER BY revenue DESC"
$t shot s docs/editor.png
$t keys s C-r
$t shot s docs/sql.png
$t stop s
echo "screenshots written to docs/"
