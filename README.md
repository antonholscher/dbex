# dbex

A fast, keyboard-driven terminal UI for exploring databases. Point it at a
connection string, fuzzy-find a table with `ctrl+p`, and browse, filter and
sort its rows. Use `ctrl+t` to open more tables in tabs.

![finder](docs/finder.png)

Supports **PostgreSQL**, **SQLite** and **MySQL/MariaDB**. All drivers are pure
Go, so it builds to a single static binary with no cgo.

## Install

```sh
go install github.com/antonholscher/dbex/cmd/dbex@latest
# or, from a checkout
make build        # -> ./bin/dbex
```

## Usage

```sh
dbex postgres://user:pass@localhost:5432/shop
dbex "host=localhost dbname=shop user=me"      # libpq key/value style
dbex ./playground/shop.db                       # any SQLite file
dbex sqlite://path/to/file.sqlite
dbex mysql://user:pass@localhost:3306/shop
```

If you don't pass an argument, dbex uses `$DBEX_URL` or `$DATABASE_URL`.

### Try it with the playground

The repository ships with `playground/shop.db`, a small shop database with
users, products, orders, reviews and a 5,000-row `events` table:

```sh
make run          # builds and opens playground/shop.db
```

To regenerate it, or to seed the same data into Postgres or MySQL:

```sh
make playground
go run ./scripts/seed -dsn 'postgres://localhost/dbex_playground'
go run ./scripts/seed -mysql 'user:pass@tcp(localhost:3306)/dbex_playground'
```

The Postgres version also adds an `analytics` schema with `uuid`, `jsonb`,
array columns and a materialized view.

## The basics

| Key | What it does |
| --- | --- |
| `ctrl+p` | Fuzzy-find a table. The preview pane shows its columns. |
| `/` | Filter the open table: type the `WHERE` clause and press enter |
| `esc` | Go back one step (close a prompt, undo a filter, leave a row, close an empty tab) |
| `ctrl+t` | Open a new tab (the table finder opens right away) |
| `:` | Run any SQL statement |

Every action that changes what you're looking at (opening a table, filtering,
opening a row) goes onto the tab's history stack, so `esc` always takes you
back exactly one step.

![table](docs/table.png)

### Filtering

Press `/` on a table and type the condition. The rest of the query is shown as
context:

![filter](docs/filter.png)

Press enter to run it. The filtered result opens on top of the full table, so
`esc` brings you back. Pressing `/` again pre-fills the current clause so you
can refine it. If the clause is invalid, the database error appears and the
prompt stays open so you can fix it. Use `↑`/`↓` in the prompt to step through
previous clauses.

![filtered](docs/filtered.png)

### Rows

Press `enter` to see the current row vertically. Long values wrap and JSON is
pretty-printed. Use `←`/`→` to step to the previous or next row.

![record](docs/record.png)

### Ad-hoc SQL

Press `:` to run any statement. A `SELECT` result works just like a table: you
can filter it with `/`, sort it with `s` and page through it. Other statements
report how many rows they affected. The table list refreshes after DDL.

![sql](docs/sql.png)

## All keys

**Global**

| Key | Action |
| --- | --- |
| `ctrl+p` | fuzzy-find a table |
| `ctrl+t` / `ctrl+w` | new tab / close tab |
| `tab` / `shift+tab` (or `]` / `[`) | next / previous tab |
| `alt+1` … `alt+9` | jump to tab |
| `:` | run SQL |
| `esc` | back one step |
| `?` | help |
| `q` / `ctrl+c` | quit |

**Table view**

| Key | Action |
| --- | --- |
| `↑↓←→` / `hjkl` | move between cells |
| `pgup` / `pgdn` (`ctrl+u` / `ctrl+d`) | page up / down |
| `g` / `G` | first / last row |
| `0` / `$` | first / last column |
| `/` | filter with a `WHERE` clause |
| `s` | sort by the current column (asc → desc → off) |
| `w` | widen the current column to fit its content (toggle) |
| `enter` | show row details |
| `y` / `Y` | copy the cell / the row as JSON (via OSC 52) |
| `e` | edit the current query as SQL |
| `r` | refresh |

**Finder**: type to filter, `↑↓` (or `ctrl+j`/`ctrl+k`) to select, `enter` to
open, `esc` to cancel.

## How it works

- Rows load in pages of 200 using `LIMIT`/`OFFSET`. The next page loads when
  you scroll near the end. A `count(*)` runs in the background for the
  `row n/total` indicator.
- Ad-hoc `SELECT`s are wrapped as `SELECT * FROM (<your query>) AS dbex_q` so
  they can be paged, filtered and sorted.
- Leaving a view (`esc`) cancels any query it still has running.
- Copying uses the OSC 52 escape sequence. This works in most modern terminals
  (iTerm2, kitty, WezTerm, Alacritty, Windows Terminal, tmux with
  `set-clipboard on`) and also over SSH.

## Development

```sh
make test         # unit + UI flow tests (uses temporary SQLite databases)
make run
./scripts/screenshots.sh   # regenerate docs/*.png (needs tmux + node + playwright)
```

Layout:

```
cmd/dbex/          entry point
internal/db/       connection-string detection, dialects, paged queries
internal/ui/       Bubble Tea model: app (tabs, stack, keys), grid, finder, prompt, views
scripts/seed/      playground data generator (SQLite / Postgres / MySQL)
scripts/tui.sh     drive dbex in tmux; scripts/ansi2png.js renders captures to PNG
```
