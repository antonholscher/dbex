# dbex

A fast, keyboard-driven terminal UI for exploring databases. Point it at a
connection string, fuzzy-find a table with `ctrl+p`, and browse, search,
filter and sort its rows. Use `ctrl+t` to open more tables in tabs, and
`ctrl+e` to write any query (joins, CTEs, aggregates) and browse its result.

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
| `/` | Quick search: find a value in any column, no SQL needed |
| `ctrl+g` | Filter with a `WHERE` clause |
| `ctrl+e` | SQL editor: run any query and browse the result |
| `esc` | Go back one step (close a prompt, undo a filter, leave a row, close an empty tab) |
| `ctrl+t` | Open a new tab (the table finder opens right away) |
| `ctrl+1` … `ctrl+9` | Jump to a tab |

Every action that changes what you're looking at (opening a table, searching,
filtering, opening a row) goes onto the tab's history stack, so `esc` always
takes you back exactly one step.

![table](docs/table.png)

### Quick search

Press `/` and type. Matches in the visible rows are highlighted as you type.
Press enter to search the **whole table**: dbex finds every row where any
column contains the text (case-insensitive) and opens those rows with the
matches highlighted. Use `n` / `N` to jump between matching cells and `esc` to
go back.

![search](docs/search.png)

### Filtering

Press `ctrl+g` on a table and type the condition. The rest of the query is shown as
context:

![filter](docs/filter.png)

Press enter to run it. The filtered result opens on top of the full table, so
`esc` brings you back. Pressing `ctrl+g` again pre-fills the current clause so
you can refine it. A filter also applies on top of a search, and the other way
round. If the clause is invalid, the database error appears and the
prompt stays open so you can fix it. Use `↑`/`↓` in the prompt to step through
previous clauses.

![filtered](docs/filtered.png)

### Rows

Press `enter` to see the current row vertically. Long values wrap and JSON is
pretty-printed. Use `←`/`→` to step to the previous or next row.

![record](docs/record.png)

### Foreign-key joins

Press `ctrl+shift+p` (or `J`) on a table to see every table it's connected to
by a foreign key. `→` means the current table references it, for example
`orders.user_id = users.id`. `←` means it references the current table, for
example `order_items.order_id = orders.id`. Pick one and dbex runs the join:

```sql
SELECT * FROM orders INNER JOIN users ON orders.user_id = users.id
```

![join](docs/join.png)

- `tab` cycles the join type: INNER → LEFT → RIGHT → FULL OUTER (MySQL has
  no FULL OUTER JOIN, so it's skipped there). `shift+tab` goes backwards.
- The current table's columns keep their names. The joined table's columns
  are prefixed (`users.email`), so every column is unique and the result can
  be searched, filtered and sorted like any table.
- Joins chain: press `J` again on the result to join a table connected to any
  table already in it (orders → users → …). Joining a table twice (or a table
  to itself, like `categories.parent_id`) gives it an alias such as
  `categories_2`.
- An active filter or search on the table is applied before joining, so you
  join exactly the rows you were looking at. `esc` steps back out of a join,
  and `e` opens the generated SQL in the editor.
- In terminals without the kitty keyboard protocol, `ctrl+shift+p` arrives as
  `ctrl+p`. Some terminals (VS Code, Windows Terminal) also use it for their
  own command palette. `J` always works.

### SQL editor

Press `ctrl+e` (or `:`) anywhere to open the SQL editor and write any
statement: joins, CTEs, aggregates, window functions. `tab` completes
keywords, table names and columns. It understands aliases, so `o.st` + `tab`
in `… FROM orders o` gives `o.status`. When there are several candidates,
pressing `tab` again cycles through them.

![editor](docs/editor.png)

Press `ctrl+r` to run (or just `enter` once the statement ends with `;`). The
result opens as a regular view in the current tab. You can search it (`/`),
filter it (`ctrl+g`), sort it (`s`) and page through it, and `esc` returns to
where you were. On an error, the editor reopens with your query and the
message. `ctrl+↑`/`ctrl+↓` step through previous queries. `esc` closes the
editor and keeps your draft for next time. `e` on any table opens its query in
the editor as a starting point.

![sql](docs/sql.png)

Statements that don't return rows report how many rows they affected. The
table list refreshes after DDL.

## All keys

**Global**

| Key | Action |
| --- | --- |
| `ctrl+p` | fuzzy-find a table |
| `ctrl+t` / `ctrl+w` | new tab / close tab |
| `gt` / `gT` (or `]` / `[`) | next / previous tab · `{n}gt` goes to tab n |
| `ctrl+1` … `ctrl+9` | jump to tab (`alt+1` … `alt+9` also works, see below) |
| `ctrl+o` / `ctrl+i` | jump back / forward in the tab's jump list (`tab` = `ctrl+i`) |
| `ctrl+e` / `:` | SQL editor |
| `esc` | back one step |
| `?` | help |
| `q` | quit (asks for confirmation) · `ctrl+c` quits immediately |

**Table view**

| Key | Action |
| --- | --- |
| `↑↓←→` / `hjkl` | move between cells |
| `ctrl+d` / `ctrl+u` | half a page down / up |
| `ctrl+f` / `ctrl+b` (`pgdn` / `pgup`) | a page down / up |
| `gg` / `G` | first / last row · `{n}G` (or `{n}gg`) goes to row n |
| `0` / `$` / `{n}\|` | first / last / nth column |
| `zz` / `zt` / `zb` | scroll so the cursor row is in the middle / top / bottom |
| `/` | quick search in every column |
| `*` | quick search for the value under the cursor |
| `n` / `N` | next / previous match |
| `ctrl+g` | filter with a `WHERE` clause |
| `s` | sort by the current column (asc → desc → off) |
| `w` | widen the current column to fit its content (toggle) |
| `H` / `L` (`shift+←` / `shift+→`) | move the current column left / right |
| `V` | hide the current column |
| `C` | column picker: fuzzy-find a column to jump to; `tab` shows / hides it |
| `J` / `ctrl+shift+p` | join a table by foreign key (see below) |
| `space` (`shift+space`) | pin / unpin the current row |
| `enter` | show row details |
| `y` / `Y` | copy the cell / the row as JSON (via OSC 52) |
| `e` | open the current query in the SQL editor |
| `r` | refresh |

Movement keys take a vim-style count: `5j`, `3l`, `2ctrl+d`, `750G`. The count
you're typing is shown in the status bar, and `esc` cancels it. `{n}G` past the
loaded rows keeps fetching pages until it gets there.

**Jump list.** Each tab keeps a jump list, like vim's. It records a position
whenever you open a new view (table, search, filter, row, SQL result) and on
big moves (`gg`, `G`, `n`/`N`). `ctrl+o` goes back through it and `ctrl+i`
goes forward. Unlike `esc`, `ctrl+o` doesn't throw away the view you leave, so
you can return to it with `ctrl+i`. A new jump from the middle of the list
drops the forward part (Neovim's `jumpoptions=stack`). Terminals without the
kitty keyboard protocol send `ctrl+i` as `tab`, so `tab` jumps forward too, as
in vim.

**Columns and pinned rows.** `H`/`L` reorder columns and `V` hides one. The
status bar shows how many are hidden. `C` lists every column (hidden ones
dimmed): `enter` jumps to the selected one and shows it if it was hidden, and
`tab` toggles its visibility. Pinned rows (`space`) stay in a band under the
header while you scroll, marked `●`, and are tinted where they appear in the
table. Pins are copies of the rows, so they survive sorting and refreshing.
The column layout and pins carry over when you search or filter the same
table (`/`, `*`, `ctrl+g`). In terminals without the kitty keyboard protocol,
`shift+space` arrives as a plain `space`, which is why both pin. Paging is on
`ctrl+f`/`ctrl+b`/`pgdn`/`pgup`.

**Finder**: type to filter, `↑↓` (or `ctrl+j`/`ctrl+k`) to select, `enter` to
open, `esc` to cancel.

**SQL editor**: `ctrl+r` (or `ctrl+enter`, `f5`) runs. `enter` runs if the
statement ends with `;` and otherwise inserts a newline. `tab` completes,
`ctrl+↑`/`ctrl+↓` browse history, `ctrl+l` clears, `esc` closes.

### A note on `ctrl+1` … `ctrl+9`

Most terminals send nothing distinguishable for ctrl+digit by default (for
example, `ctrl+3` is the same byte as `esc`). dbex turns on the kitty keyboard
protocol and xterm's `modifyOtherKeys`, so `ctrl+1` … `ctrl+9` work in kitty,
WezTerm, Ghostty, foot, Alacritty, iTerm2 (with "Report keys using CSI u"
enabled), Windows Terminal and xterm. Inside tmux, add `set -s extended-keys on`
to your config. If your terminal can't report them, use `alt+1` … `alt+9`.

## How it works

- Rows load in pages of 200 using `LIMIT`/`OFFSET`. The next page loads when
  you scroll near the end. A `count(*)` runs in the background for the
  `row n/total` indicator.
- Ad-hoc `SELECT`s are wrapped as `SELECT * FROM (<your query>) AS dbex_q` so
  they can be paged, searched, filtered and sorted.
- Quick search compiles to `CAST(col AS TEXT) ILIKE '%term%' OR …` across all
  columns (`LIKE` on SQLite, `CAST(… AS CHAR) LIKE` on MySQL). Wildcards and
  quotes in the search term are escaped, so they match literally.
- Leaving a view (`esc`) cancels any query it still has running.
- Column metadata and foreign keys for every table are loaded once at startup
  (one query each). They feed the finder preview, editor completion and the
  join finder.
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
internal/ui/       Bubble Tea v2 model: app (tabs, stack, keys), grid, finder, prompt, editor, views
scripts/seed/      playground data generator (SQLite / Postgres / MySQL)
scripts/tui.sh     drive dbex in tmux; scripts/ansi2png.js renders captures to PNG
```
