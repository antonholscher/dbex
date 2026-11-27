package ui

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/antonholscher/dbex/internal/db"
	"github.com/charmbracelet/x/ansi"
)

func fixture(t *testing.T) *db.Conn {
	t.Helper()
	file := filepath.Join(t.TempDir(), "ui.db")
	raw, err := sql.Open("sqlite", "file:"+file)
	if err != nil {
		t.Fatal(err)
	}
	stmts := []string{
		`CREATE TABLE orders (id INTEGER PRIMARY KEY, status TEXT, total REAL, payload TEXT)`,
		`CREATE TABLE order_items (order_id INTEGER REFERENCES orders(id), sku TEXT, user_id INTEGER REFERENCES users(id))`,
		`CREATE TABLE users (id INTEGER PRIMARY KEY, email TEXT)`,
	}
	for i := 1; i <= 1000; i++ {
		status := []string{"paid", "shipped", "cancelled"}[i%3]
		stmts = append(stmts, fmt.Sprintf(`INSERT INTO orders VALUES (%d, '%s', %d.5, '{"n": %d, "tags": ["a", "b"], "comment": "a fairly long piece of json text"}')`, i, status, i, i))
	}
	stmts = append(stmts, `INSERT INTO users VALUES (1, 'a@example.com'), (2, NULL)`)
	for i := 1; i <= 10; i++ { // two items for each of the first ten orders
		stmts = append(stmts, fmt.Sprintf(`INSERT INTO order_items VALUES (%d, 'SKU-%d-A', 1), (%d, 'SKU-%d-B', 2)`, i, i, i, i))
	}
	tx, _ := raw.Begin()
	for _, s := range stmts {
		if _, err := tx.Exec(s); err != nil {
			t.Fatalf("%v: %s", err, s)
		}
	}
	tx.Commit()
	raw.Close()
	c, err := db.Open(context.Background(), file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// run executes a command synchronously and feeds resulting messages back
// into the app. Commands that do not finish quickly (ticks) are skipped.
func run(a *App, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	ch := make(chan tea.Msg, 1)
	go func() { ch <- cmd() }()
	var msg tea.Msg
	select {
	case msg = <-ch:
	case <-time.After(300 * time.Millisecond):
		return
	}
	switch m := msg.(type) {
	case nil:
	case tea.BatchMsg:
		for _, c := range m {
			run(a, c)
		}
	default:
		_, next := a.Update(m)
		run(a, next)
	}
}

func send(a *App, msgs ...tea.Msg) {
	for _, m := range msgs {
		_, cmd := a.Update(m)
		run(a, cmd)
	}
}

// key builds a key press from its string form, e.g. "enter", "ctrl+p",
// "alt+2" or "j".
func key(s string) tea.Msg {
	var mod tea.KeyMod
	for {
		switch {
		case strings.HasPrefix(s, "ctrl+") && len(s) > 5:
			mod |= tea.ModCtrl
			s = s[5:]
			continue
		case strings.HasPrefix(s, "alt+") && len(s) > 4:
			mod |= tea.ModAlt
			s = s[4:]
			continue
		case strings.HasPrefix(s, "shift+") && len(s) > 6:
			mod |= tea.ModShift
			s = s[6:]
			continue
		}
		break
	}
	special := map[string]rune{
		"enter": tea.KeyEnter, "esc": tea.KeyEscape, "tab": tea.KeyTab, "up": tea.KeyUp,
		"down": tea.KeyDown, "left": tea.KeyLeft, "right": tea.KeyRight, "backspace": tea.KeyBackspace,
		"space": tea.KeySpace, "pgdown": tea.KeyPgDown, "pgup": tea.KeyPgUp,
	}
	if code, ok := special[s]; ok {
		return tea.KeyPressMsg{Code: code, Mod: mod}
	}
	r := []rune(s)[0]
	if mod != 0 {
		return tea.KeyPressMsg{Code: r, Mod: mod}
	}
	return tea.KeyPressMsg{Code: r, Text: s}
}

func typeText(a *App, s string) {
	for _, r := range s {
		send(a, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

func newApp(t *testing.T) *App {
	a := New(fixture(t))
	send(a, tea.WindowSizeMsg{Width: 120, Height: 30})
	run(a, a.Init())
	if len(a.tables) != 3 {
		t.Fatalf("tables = %v (err %v)", a.tables, a.tablesErr)
	}
	return a
}

func top(a *App) view { return a.cur().top() }

func topTable(t *testing.T, a *App) *tableView {
	t.Helper()
	v, ok := top(a).(*tableView)
	if !ok {
		t.Fatalf("top view is %T, want *tableView", top(a))
	}
	return v
}

func screen(a *App) string { return ansi.Strip(a.render()) }

func openTable(t *testing.T, a *App, query string) *tableView {
	t.Helper()
	send(a, key("ctrl+p"))
	if a.finder == nil {
		t.Fatal("finder did not open")
	}
	typeText(a, query)
	send(a, key("enter"))
	if a.finder != nil {
		t.Fatal("finder still open")
	}
	return topTable(t, a)
}

func TestFinderOpensTable(t *testing.T) {
	a := newApp(t)
	send(a, key("ctrl+p"))
	typeText(a, "oi") // fuzzy: order_items
	if got := a.finder.names[a.finder.matches[0].idx]; got != "order_items" {
		t.Fatalf("best match = %s", got)
	}
	if !strings.Contains(screen(a), "order_items") {
		t.Fatal("finder not rendered")
	}
	send(a, key("esc"))
	if a.finder != nil || len(a.cur().stack) != 1 {
		t.Fatal("esc should close the finder without opening anything")
	}

	v := openTable(t, a, "orders")
	if v.name != "orders" || len(v.grid.rows) != pageSize || !v.hasMore {
		t.Fatalf("view: name=%s rows=%d more=%v err=%v", v.name, len(v.grid.rows), v.hasMore, v.err)
	}
	if v.totalState != 2 || v.total != 1000 {
		t.Fatalf("count = %d (state %d)", v.total, v.totalState)
	}
	if s := screen(a); !strings.Contains(s, "row 1/1,000") || !strings.Contains(s, `SELECT * FROM "orders"`) {
		t.Fatalf("status line missing:\n%s", s)
	}
}

func TestWhereFilterAndEscBack(t *testing.T) {
	a := newApp(t)
	base := openTable(t, a, "orders")

	send(a, key("ctrl+g"))
	if a.prompt == nil || a.prompt.kind != promptWhere {
		t.Fatal("where prompt not open")
	}
	if !strings.Contains(screen(a), `SELECT * FROM "orders" WHERE`) {
		t.Fatal("prompt prefix not shown")
	}
	typeText(a, "status = 'cancelled' AND id < 100")
	send(a, key("enter"))

	v := topTable(t, a)
	if v == base || v.where != "status = 'cancelled' AND id < 100" {
		t.Fatalf("filtered view not pushed: %+v", v.where)
	}
	if len(v.grid.rows) != 33 {
		t.Fatalf("filtered rows = %d", len(v.grid.rows))
	}
	for _, r := range v.grid.rows {
		if r[1].Val != "cancelled" {
			t.Fatalf("unexpected row %v", r)
		}
	}
	if len(a.cur().stack) != 3 {
		t.Fatalf("stack depth = %d", len(a.cur().stack))
	}

	// ctrl+g again pre-fills the current clause for refinement.
	send(a, key("ctrl+g"))
	if a.prompt.input.Value() != v.where {
		t.Fatalf("prompt prefill = %q", a.prompt.input.Value())
	}
	send(a, key("esc"))
	if a.prompt != nil || top(a) != v {
		t.Fatal("esc should only close the prompt")
	}

	send(a, key("esc"))
	if top(a) != base {
		t.Fatal("esc should return to the unfiltered table")
	}
	send(a, key("esc"))
	if _, ok := top(a).(*welcomeView); !ok {
		t.Fatalf("expected welcome view, got %T", top(a))
	}
}

func TestBadWhereReopensPrompt(t *testing.T) {
	a := newApp(t)
	base := openTable(t, a, "orders")
	send(a, key("ctrl+g"))
	typeText(a, "nope = 1")
	send(a, key("enter"))
	if top(a) != base {
		t.Fatal("failed query should not stay on the stack")
	}
	if a.prompt == nil || a.prompt.err == nil || a.prompt.input.Value() != "nope = 1" {
		t.Fatalf("prompt should be reopened with the error: %+v", a.prompt)
	}
	if !strings.Contains(screen(a), "no such column: nope") {
		t.Fatal("error not displayed")
	}
	// Fix it and run again.
	send(a, key("ctrl+u"))
	typeText(a, "id = 7")
	send(a, key("enter"))
	if v := topTable(t, a); len(v.grid.rows) != 1 || v.grid.rows[0][0].Val != "7" {
		t.Fatalf("rows = %v", v.grid.rows)
	}
}

func TestTabs(t *testing.T) {
	a := newApp(t)
	openTable(t, a, "orders")

	send(a, key("ctrl+t"))
	if len(a.tabs) != 2 || a.active != 1 || a.finder == nil {
		t.Fatal("ctrl+t should open a new tab with the finder")
	}
	send(a, key("esc"))
	if len(a.tabs) != 1 || a.active != 0 {
		t.Fatal("cancelling the finder of a new tab should close it")
	}

	send(a, key("ctrl+t"))
	typeText(a, "users")
	send(a, key("enter"))
	if topTable(t, a).name != "users" {
		t.Fatal("users not opened in new tab")
	}
	s := screen(a)
	if !strings.Contains(s, "1 orders") || !strings.Contains(s, "2 users") {
		t.Fatalf("tab bar wrong:\n%s", strings.Split(s, "\n")[0])
	}
	send(a, key("g"), key("t"))
	if a.active != 0 || topTable(t, a).name != "orders" {
		t.Fatal("tab should switch to the first tab")
	}
	send(a, key("alt+2"))
	if a.active != 1 {
		t.Fatal("alt+2 should switch to the second tab")
	}
	// esc twice: back to welcome, then the (now empty) tab closes.
	send(a, key("esc"), key("esc"))
	if len(a.tabs) != 1 {
		t.Fatalf("tabs = %d", len(a.tabs))
	}
	send(a, key("ctrl+w"))
	if _, ok := top(a).(*welcomeView); !ok || len(a.tabs) != 1 {
		t.Fatal("closing the last tab should leave a fresh tab")
	}
}

func TestSortPagingAndRecord(t *testing.T) {
	a := newApp(t)
	v := openTable(t, a, "orders")

	send(a, key("s"))
	if v.grid.sortCol != "id" || v.grid.sortDesc {
		t.Fatal("first s sorts ascending")
	}
	send(a, key("s"))
	if !v.grid.sortDesc || v.grid.rows[0][0].Val != "1000" {
		t.Fatalf("second s sorts descending, first row = %v", v.grid.rows[0])
	}
	send(a, key("s"))
	if v.grid.sortCol != "" {
		t.Fatal("third s clears the sort")
	}

	// Jump to the end repeatedly: more pages load until everything is in.
	for i := 0; i < 10 && v.hasMore; i++ {
		send(a, key("G"))
	}
	if len(v.grid.rows) != 1000 || v.hasMore {
		t.Fatalf("rows after paging = %d more=%v", len(v.grid.rows), v.hasMore)
	}
	if v.grid.rows[999][0].Val != "1000" {
		t.Fatalf("last row = %v", v.grid.rows[999])
	}

	send(a, key("g"), key("g"), key("l"), key("l"), key("l"), key("enter"))
	r, ok := top(a).(*recordView)
	if !ok {
		t.Fatalf("enter should open the record view, got %T", top(a))
	}
	if r.cursor != 3 || r.row[0].Val != "1" {
		t.Fatalf("record cursor=%d row=%v", r.cursor, r.row)
	}
	if s := screen(a); !strings.Contains(s, `"tags": [`) {
		t.Fatalf("JSON should be pretty-printed:\n%s", s)
	}
	send(a, key("l"))
	if r.row[0].Val != "2" || v.grid.cursor != 1 {
		t.Fatal("right arrow should move to the next row")
	}
	send(a, key("esc"))
	if top(a) != v {
		t.Fatal("esc returns to the table")
	}
}

func TestSQLEditor(t *testing.T) {
	a := newApp(t)
	send(a, key("ctrl+e"))
	if a.editor == nil {
		t.Fatal("ctrl+e should open the SQL editor")
	}
	// Multi-line: enter inserts a newline until the statement ends with ";".
	typeText(a, "SELECT o.status, count(*) AS n")
	send(a, key("enter"))
	if a.editor == nil || !strings.Contains(a.editor.value(), "\n") {
		t.Fatal("enter without ; should insert a newline")
	}
	typeText(a, "FROM orders o JOIN users u ON u.id = o.id % 2 + 1 GROUP BY o.status;")
	send(a, key("enter"))
	if a.editor != nil {
		t.Fatal("enter after ; should run the statement")
	}
	v := topTable(t, a)
	if v.hasTable || len(v.grid.rows) != 3 || len(v.grid.cols) != 2 {
		t.Fatalf("join result: rows=%d cols=%v err=%v", len(v.grid.rows), v.grid.cols, v.err)
	}

	// Filter and sort the ad-hoc result.
	send(a, key("ctrl+g"))
	typeText(a, "n > 333")
	send(a, key("enter"))
	f := topTable(t, a)
	if len(f.grid.rows) != 1 || f.grid.rows[0][0].Val != "shipped" {
		t.Fatalf("filtered raw rows = %v err=%v", f.grid.rows, f.err)
	}
	send(a, key("esc"), key("esc"))

	// The editor remembers the draft; ctrl+l clears it; ctrl+r runs.
	send(a, key(":"))
	if !strings.Contains(a.editor.value(), "GROUP BY o.status") {
		t.Fatalf("draft not kept: %q", a.editor.value())
	}
	send(a, key("ctrl+l"))
	typeText(a, "CREATE TABLE extra (x INTEGER)")
	send(a, key("ctrl+r"))
	if v := topTable(t, a); !v.noColumns || v.err != nil {
		t.Fatalf("DDL: noColumns=%v err=%v", v.noColumns, v.err)
	}
	if len(a.tables) != 4 {
		t.Fatal("table list should refresh after DDL")
	}

	// Errors reopen the editor with the text and the error.
	send(a, key("ctrl+e"), key("ctrl+l"))
	typeText(a, "SELEC 1")
	send(a, key("ctrl+r"))
	if a.editor == nil || a.editor.err == nil || a.editor.value() != "SELEC 1" {
		t.Fatal("syntax error should reopen the editor")
	}
	// History: ctrl+up recalls earlier statements.
	send(a, key("ctrl+up"))
	if a.editor.value() != "CREATE TABLE extra (x INTEGER)" {
		t.Fatalf("history = %q", a.editor.value())
	}
	send(a, key("esc"))
	if a.editor != nil {
		t.Fatal("esc closes the editor")
	}
}

func TestEditorCompletion(t *testing.T) {
	a := newApp(t)
	send(a, key("ctrl+e"))
	e := a.editor
	typeText(a, "sel")
	send(a, key("tab"))
	if e.value() != "select" {
		t.Fatalf("keyword completion: %q", e.value())
	}
	typeText(a, " o.st")
	send(a, key("tab"))
	// "o" is not bound to a table yet: nothing to complete.
	typeText(a, " FROM orders o WHERE o.st")
	send(a, key("tab"))
	if !strings.HasSuffix(e.value(), "o.status") {
		t.Fatalf("alias column completion: %q", e.value())
	}
	typeText(a, " AND us")
	send(a, key("tab"))
	if len(e.cands) != 2 { // users, using
		t.Fatalf("candidates = %v", e.cands)
	}
	typeText(a, "e")
	send(a, key("tab"))
	if !strings.HasSuffix(e.value(), "users") {
		t.Fatalf("table completion: %q", e.value())
	}
	typeText(a, " ORDER BY rev")
	send(a, key("tab"))
	if !strings.HasSuffix(e.value(), "ORDER BY rev") {
		t.Fatalf("no alias yet: %q", e.value())
	}
	send(a, key("ctrl+l"))
	typeText(a, "SELECT sum(total) AS revenue FROM orders ORDER BY rev")
	send(a, key("tab"))
	if !strings.HasSuffix(e.value(), "ORDER BY revenue") {
		t.Fatalf("output alias completion: %q", e.value())
	}
	send(a, key("ctrl+l"))
	typeText(a, " ord")
	send(a, key("tab"))
	if !strings.HasSuffix(e.value(), " order") || len(e.cands) < 2 {
		t.Fatalf("ambiguous completion should extend to the common prefix: %q %v", e.value(), e.cands)
	}
	first := e.cands[0]
	send(a, key("tab"))
	if !strings.HasSuffix(e.value(), " "+first) {
		t.Fatalf("second tab should insert the first candidate: %q", e.value())
	}
	send(a, key("tab"))
	if !strings.HasSuffix(e.value(), " "+e.cands[1]) || e.candIdx != 1 {
		t.Fatalf("third tab should cycle: %q", e.value())
	}
}

func TestQuickSearch(t *testing.T) {
	a := newApp(t)
	base := openTable(t, a, "orders")
	send(a, key("/"))
	if a.prompt == nil || a.prompt.kind != promptSearch {
		t.Fatal("/ should open quick search")
	}
	typeText(a, "SHIPPED")
	if base.grid.highlight != "SHIPPED" {
		t.Fatal("typing should highlight matches live")
	}
	if !strings.Contains(screen(a), "search orders:") {
		t.Fatal("search prompt not rendered")
	}
	send(a, key("esc"))
	if base.grid.highlight != "" || top(a) != base {
		t.Fatal("esc cancels the search and clears the highlight")
	}

	send(a, key("/"))
	typeText(a, "SHIPPED")
	send(a, key("enter"))
	v := topTable(t, a)
	if v == base || v.search != "SHIPPED" {
		t.Fatal("enter should push a search result view")
	}
	// Searches every row in the table (not just the loaded page), any column.
	if v.total != 334 && v.totalState == 2 || len(v.grid.rows) != pageSize || !v.hasMore {
		t.Fatalf("search result: rows=%d total=%d more=%v err=%v", len(v.grid.rows), v.total, v.hasMore, v.err)
	}
	if v.totalState != 2 || v.total != 334 {
		t.Fatalf("count = %d (state %d)", v.total, v.totalState)
	}
	if s := screen(a); !strings.Contains(s, `search "SHIPPED"`) || !strings.Contains(s, "orders /SHIPPED") {
		t.Fatalf("search not shown in status/tab:\n%s", s)
	}
	// n / N jump between matching cells.
	send(a, key("n"))
	if v.grid.cursor != 0 || v.grid.col != 1 {
		t.Fatalf("n should jump to the status column: row %d col %d", v.grid.cursor, v.grid.col)
	}
	send(a, key("n"))
	if v.grid.cursor != 1 || v.grid.col != 1 {
		t.Fatalf("second n: row %d col %d", v.grid.cursor, v.grid.col)
	}
	send(a, key("N"))
	if v.grid.cursor != 0 {
		t.Fatal("N goes back")
	}

	// Search results can be filtered further with a WHERE clause, and a
	// search for something absent shows no rows.
	send(a, key("ctrl+g"))
	typeText(a, "id < 10")
	send(a, key("enter"))
	if f := topTable(t, a); len(f.grid.rows) != 3 || f.search != "SHIPPED" {
		t.Fatalf("where on search: %d rows", len(f.grid.rows))
	}
	send(a, key("/"), key("ctrl+u"))
	typeText(a, "zzz-nothing")
	send(a, key("enter"))
	if f := topTable(t, a); len(f.grid.rows) != 0 || f.err != nil {
		t.Fatalf("empty search: %d rows err=%v", len(f.grid.rows), f.err)
	}
	send(a, key("esc"), key("esc"), key("esc"))
	if top(a) != base {
		t.Fatal("esc steps back through the search views")
	}
}

func TestQuitConfirmAndCtrlDigitTabs(t *testing.T) {
	a := newApp(t)
	send(a, key("q"))
	if !a.confirmQuit || !strings.Contains(screen(a), "Quit dbex?") {
		t.Fatal("q should ask for confirmation")
	}
	send(a, key("n"))
	if a.confirmQuit {
		t.Fatal("n cancels")
	}
	send(a, key("q"))
	_, cmd := a.Update(key("y"))
	if cmd == nil {
		t.Fatal("y should quit")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("y should return tea.Quit")
	}

	a = newApp(t)
	openTable(t, a, "orders")
	send(a, key("ctrl+t"))
	typeText(a, "users")
	send(a, key("enter"))
	send(a, key("ctrl+1"))
	if a.active != 0 {
		t.Fatal("ctrl+1 should switch to the first tab")
	}
	send(a, key("ctrl+2"))
	if a.active != 1 {
		t.Fatal("ctrl+2 should switch to the second tab")
	}
	send(a, key("ctrl+9"))
	if a.active != 1 {
		t.Fatal("ctrl+9 with two tabs does nothing")
	}
}

func TestRenderSizes(t *testing.T) {
	a := newApp(t)
	openTable(t, a, "orders")
	send(a, key("enter"))
	send(a, key("esc"), key("/"))
	for _, sz := range [][2]int{{120, 30}, {80, 24}, {40, 10}, {20, 5}, {10, 3}} {
		send(a, tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		for _, state := range []func(){
			func() {},
			func() { send(a, key("esc"), key("ctrl+p")) },
			func() { send(a, key("esc"), key("?")) },
			func() { send(a, key("esc"), key("enter")) },
		} {
			state()
			out := a.render()
			lines := strings.Split(out, "\n")
			if len(lines) > sz[1] && sz[1] >= 5 {
				t.Errorf("%dx%d: %d lines rendered", sz[0], sz[1], len(lines))
			}
		}
		send(a, key("esc"), key("esc"))
	}
}

func TestRowJSONAndWide(t *testing.T) {
	got := rowJSON([]string{"id", "name", "meta", "note"}, []db.Cell{
		{Val: "1"}, {Val: `Bob "B"`}, {Val: `{"a": 1}`}, {Null: true},
	})
	want := `{"id": 1, "name": "Bob \"B\"", "meta": {"a": 1}, "note": null}`
	if got != want {
		t.Fatalf("rowJSON = %s", got)
	}

	a := newApp(t)
	v := openTable(t, a, "orders")
	send(a, key("l"), key("l"), key("l"))
	before := v.grid.colWidth(3, 120)
	send(a, key("w"))
	after := v.grid.colWidth(3, 120)
	if after <= before {
		t.Fatalf("w should widen the payload column: %d -> %d", before, after)
	}
	send(a, key("w"))
	if v.grid.colWidth(3, 120) != before {
		t.Fatal("w again should restore the width")
	}
}

func TestVimMovement(t *testing.T) {
	a := newApp(t)
	v := openTable(t, a, "orders")
	g := &v.grid
	_, h := a.bodySize()
	half := g.bodyHeight(h) / 2

	send(a, key("5"), key("j"))
	if g.cursor != 5 {
		t.Fatalf("5j: cursor %d", g.cursor)
	}
	send(a, key("1"), key("2"))
	if !strings.Contains(screen(a), "12") || a.count != 12 {
		t.Fatal("a pending count should show in the status bar")
	}
	send(a, key("esc"))
	if a.count != 0 || top(a) != v {
		t.Fatal("esc clears a pending count without going back")
	}
	send(a, key("ctrl+d"))
	if g.cursor != 5+half {
		t.Fatalf("ctrl+d moves half a page: %d", g.cursor)
	}
	send(a, key("ctrl+u"))
	if g.cursor != 5 {
		t.Fatalf("ctrl+u: %d", g.cursor)
	}
	send(a, key("3"), key("l"))
	if g.col != 3 {
		t.Fatalf("3l: col %d", g.col)
	}
	send(a, key("2"), key("|"))
	if g.col != 1 {
		t.Fatalf("2|: col %d", g.col)
	}
	send(a, key("0"))
	if g.col != 0 {
		t.Fatal("0 goes to the first column when no count is pending")
	}
	send(a, key("1"), key("0"), key("j"))
	if g.cursor != 15 {
		t.Fatalf("10j (0 extends a count): %d", g.cursor)
	}
	send(a, key("z"), key("t"))
	if g.rowOff != 15 {
		t.Fatalf("zt: rowOff %d", g.rowOff)
	}
	send(a, key("z"), key("z"))
	if g.rowOff != 15-g.bodyHeight(h)/2 {
		t.Fatalf("zz: rowOff %d", g.rowOff)
	}

	// {n}G beyond the loaded rows pages in more rows until it gets there.
	send(a, key("7"), key("5"), key("0"), key("G"))
	if g.cursor != 749 || len(g.rows) < 750 || g.rows[749][0].Val != "750" {
		t.Fatalf("750G: cursor %d, %d rows loaded", g.cursor, len(g.rows))
	}
	send(a, key("g"), key("g"))
	if g.cursor != 0 {
		t.Fatal("gg goes to the first row")
	}
	send(a, key("4"), key("2"), key("g"), key("g"))
	if g.cursor != 41 {
		t.Fatalf("42gg: %d", g.cursor)
	}
}

func TestJumpList(t *testing.T) {
	a := newApp(t)
	orders := openTable(t, a, "orders")
	send(a, key("1"), key("0"), key("0"), key("G")) // jump within orders
	send(a, key("ctrl+p"))
	typeText(a, "users")
	send(a, key("enter")) // jump to another view
	users := topTable(t, a)
	send(a, key("j"))

	send(a, key("ctrl+o"))
	if top(a) != orders || orders.grid.cursor != 99 {
		t.Fatalf("ctrl+o should return to orders row 100, got %T cursor %d", top(a), orders.grid.cursor)
	}
	send(a, key("ctrl+o"))
	if top(a) != orders || orders.grid.cursor != 0 {
		t.Fatalf("second ctrl+o: before the 100G jump, cursor %d", orders.grid.cursor)
	}
	send(a, key("ctrl+o"))
	if _, ok := top(a).(*welcomeView); !ok {
		t.Fatalf("third ctrl+o: the tab's start, got %T", top(a))
	}
	// ctrl+i (and tab, which terminals often send for it) go forward again.
	send(a, key("ctrl+i"))
	if top(a) != orders || orders.grid.cursor != 0 {
		t.Fatal("ctrl+i forward to orders row 1")
	}
	send(a, key("tab"), key("tab"))
	if top(a) != users || users.grid.cursor != 1 {
		t.Fatalf("tab tab forward to users where we left it: %T cursor %d", top(a), users.grid.cursor)
	}
	send(a, key("tab"))
	if !strings.Contains(screen(a), "newest jump") {
		t.Fatal("no further forward jumps")
	}

	// A new jump from the middle of the list drops the forward entries.
	send(a, key("ctrl+o"), key("ctrl+o"))
	send(a, key("G"))
	send(a, key("ctrl+i"))
	if top(a) != orders {
		t.Fatal("forward history was replaced by the new jump")
	}

	// esc still discards; ctrl+o from there continues backwards.
	send(a, key("enter"))
	if _, ok := top(a).(*recordView); !ok {
		t.Fatal("enter opens the record view")
	}
	send(a, key("esc"))
	if top(a) != orders {
		t.Fatal("esc pops the record view")
	}
}

func TestStarSearchAndTabsVim(t *testing.T) {
	a := newApp(t)
	v := openTable(t, a, "orders")
	send(a, key("l")) // status column, row 1: "shipped"
	send(a, key("*"))
	s := topTable(t, a)
	if s == v || s.search != "shipped" || s.total != 334 {
		t.Fatalf("* should search for the cell value: %q total %d", s.search, s.total)
	}
	send(a, key("3"), key("n"))
	if s.grid.cursor != 2 {
		t.Fatalf("3n: row %d", s.grid.cursor)
	}

	send(a, key("ctrl+t"))
	typeText(a, "users")
	send(a, key("enter"))
	send(a, key("ctrl+t"))
	typeText(a, "order_items")
	send(a, key("enter"))
	send(a, key("g"), key("t"))
	if a.active != 0 {
		t.Fatal("gt wraps to the first tab")
	}
	send(a, key("g"), key("T"))
	if a.active != 2 {
		t.Fatal("gT wraps to the last tab")
	}
	send(a, key("2"), key("g"), key("t"))
	if a.active != 1 {
		t.Fatal("2gt goes to tab 2")
	}
}

func TestColumnLayout(t *testing.T) {
	a := newApp(t)
	v := openTable(t, a, "orders") // id, status, total, payload
	g := &v.grid

	send(a, key("L"))
	if g.col != 1 || g.dc() != 0 || g.cols[g.vis[0]] != "status" {
		t.Fatalf("L moves the column right: vis=%v col=%d", g.vis, g.col)
	}
	if !strings.HasPrefix(strings.TrimSpace(strings.Split(screen(a), "\n")[1]), "│ status") {
		t.Fatalf("header should start with status:\n%s", strings.Split(screen(a), "\n")[1])
	}
	send(a, key("shift+left"))
	if g.col != 0 || g.vis[0] != 0 {
		t.Fatal("shift+left moves it back")
	}
	send(a, key("H"))
	if g.vis[0] != 0 {
		t.Fatal("H at the left edge does nothing")
	}

	// Sorting and the record view use the column under the cursor.
	send(a, key("L"), key("L")) // id is now third: status, total, id
	if g.cols[g.dc()] != "id" || g.col != 2 {
		t.Fatalf("after two L: %v col %d", g.vis, g.col)
	}
	send(a, key("s"), key("s"))
	if g.sortCol != "id" || !g.sortDesc || g.rows[0][0].Val != "1000" || g.cols[g.vis[2]] != "id" {
		t.Fatalf("sort by moved column, layout kept on reload: sort=%s vis=%v", g.sortCol, g.vis)
	}

	// Hide a column; it's gone from the grid and listed in the status bar.
	send(a, key("0"), key("V")) // hide status
	if len(g.vis) != 3 || g.hidden[1] != true || !strings.Contains(screen(a), "1 hidden") {
		t.Fatalf("V hides the column: vis=%v", g.vis)
	}
	if strings.Contains(strings.Split(screen(a), "\n")[1], "status") {
		t.Fatal("hidden column still rendered")
	}

	// Layout carries over to a search on the same table.
	send(a, key("/"))
	typeText(a, "cancelled")
	send(a, key("enter"))
	s := topTable(t, a)
	if len(s.grid.vis) != 3 || !s.grid.hidden[1] || s.grid.cols[s.grid.vis[1]] != "id" {
		t.Fatalf("derived view layout: vis=%v hidden=%v", s.grid.vis, s.grid.hidden)
	}
	send(a, key("esc"))

	// The column picker shows hidden columns and can show them again.
	send(a, key("C"))
	if a.finder == nil || a.finder.kind != finderColumns || !strings.Contains(screen(a), "hidden") {
		t.Fatal("C opens the column picker")
	}
	typeText(a, "stat")
	send(a, key("enter"))
	if a.finder != nil || g.hidden[1] || g.cols[g.dc()] != "status" {
		t.Fatalf("enter shows and jumps to the column: hidden=%v dc=%d", g.hidden, g.dc())
	}
	send(a, key("C"))
	typeText(a, "payload")
	send(a, key("tab"))
	if !g.hidden[3] || a.finder == nil {
		t.Fatal("tab hides from the picker and keeps it open")
	}
	send(a, key("tab"))
	if g.hidden[3] {
		t.Fatal("tab again shows it")
	}
	send(a, key("esc"))

	// Can't hide the last column.
	for i := 0; i < 5; i++ {
		send(a, key("V"))
	}
	if len(g.vis) != 1 || !strings.Contains(screen(a), "last visible column") {
		t.Fatalf("vis=%v", g.vis)
	}
}

func TestPinRows(t *testing.T) {
	a := newApp(t)
	v := openTable(t, a, "orders")
	g := &v.grid
	_, h := a.bodySize()
	bodyBefore := g.bodyHeight(h)

	send(a, key("2"), key("j"), key("space")) // pin row 3
	if len(g.pins) != 1 || g.pins[0][0].Val != "3" {
		t.Fatalf("space pins the cursor row: %v", g.pins)
	}
	if g.bodyHeight(h) != bodyBefore-2 {
		t.Fatal("the pinned band takes a row plus a divider")
	}
	send(a, key("shift+space")) // also works with shift
	if len(g.pins) != 0 {
		t.Fatal("pinning a pinned row unpins it")
	}
	send(a, key("shift+space"))
	send(a, key("1"), key("0"), key("0"), key("j"))
	sc := screen(a)
	lines := strings.Split(sc, "\n")
	if !strings.Contains(lines[3], "●") || !strings.Contains(lines[3], "3.5") {
		t.Fatalf("pinned row should stay visible at the top while scrolled:\n%s", strings.Join(lines[:6], "\n"))
	}
	a.flash = ""
	if !strings.Contains(screen(a), "1 pinned") {
		t.Fatal("status shows the pin count")
	}

	// Pins survive sorting and carry over to a filtered view of the table.
	send(a, key("s"), key("s"))
	if len(g.pins) != 1 {
		t.Fatal("pins survive a sort")
	}
	send(a, key("ctrl+g"))
	typeText(a, "id > 900")
	send(a, key("enter"))
	f := topTable(t, a)
	if len(f.grid.pins) != 1 || !strings.Contains(strings.Split(screen(a), "\n")[3], "●") {
		t.Fatal("pins carry over to a WHERE view")
	}
	// A different table doesn't get them.
	send(a, key("ctrl+p"))
	typeText(a, "users")
	send(a, key("enter"))
	if len(topTable(t, a).grid.pins) != 0 {
		t.Fatal("pins are per relation")
	}
}

func TestForeignKeyJoins(t *testing.T) {
	a := newApp(t)
	orders := openTable(t, a, "orders")

	send(a, key("J"))
	if a.finder == nil || a.finder.kind != finderJoins {
		t.Fatal("J opens the join finder")
	}
	if len(a.finder.items) != 1 || a.finder.items[0].name != "order_items" ||
		!strings.Contains(a.finder.items[0].tag, "← orders.id = order_items.order_id") {
		t.Fatalf("candidates: %+v", a.finder.items)
	}
	if !strings.Contains(screen(a), "join · INNER") {
		t.Fatal("join type shown in the title")
	}
	send(a, key("enter"))
	j := topTable(t, a)
	if j.join == nil || j.err != nil || len(j.grid.rows) != 20 {
		t.Fatalf("inner join: rows=%d err=%v", len(j.grid.rows), j.err)
	}
	wantCols := "id,status,total,payload,order_items.order_id,order_items.sku,order_items.user_id"
	if got := strings.Join(j.grid.cols, ","); got != wantCols {
		t.Fatalf("columns: %s", got)
	}
	sc := screen(a)
	if !strings.Contains(sc, "SELECT * FROM orders INNER JOIN order_items ON orders.id = order_items.order_id") ||
		!strings.Contains(sc, "orders+order_items") {
		t.Fatalf("status/tab should show the join:\n%s", sc)
	}

	// Join results can be searched and sorted like any other result.
	send(a, key("/"))
	typeText(a, "SKU-3-")
	send(a, key("enter"))
	if s := topTable(t, a); len(s.grid.rows) != 2 || s.err != nil {
		t.Fatalf("search on join: %d rows, %v", len(s.grid.rows), s.err)
	}
	send(a, key("esc"))
	send(a, key("$"), key("s"), key("s"))
	if j.err != nil || j.grid.sortCol != "order_items.user_id" {
		t.Fatalf("sort on joined column: %v", j.err)
	}

	// Chain: from orders+order_items, the users table is now reachable.
	send(a, key("J"))
	if len(a.finder.items) != 1 || a.finder.items[0].name != "users" ||
		!strings.Contains(a.finder.items[0].tag, "→ order_items.user_id = users.id") {
		t.Fatalf("chained candidates: %+v", a.finder.items)
	}
	send(a, key("enter"))
	c := topTable(t, a)
	if len(c.grid.rows) != 20 || !strings.HasSuffix(strings.Join(c.grid.cols, ","), "users.id,users.email") {
		t.Fatalf("chained join: rows=%d cols=%v err=%v", len(c.grid.rows), c.grid.cols, c.err)
	}
	// e opens the real SQL (with the renamed columns) in the editor.
	send(a, key("e"))
	if !strings.Contains(a.editor.value(), `"users"."email" AS "users.email"`) {
		t.Fatalf("editor SQL: %s", a.editor.value())
	}
	send(a, key("esc"), key("esc"), key("esc"))
	if top(a) != orders {
		t.Fatal("esc steps back through the joins")
	}

	// tab cycles the join type: LEFT keeps orders without items.
	send(a, key("J"), key("tab"))
	if !strings.Contains(screen(a), "join · LEFT") {
		t.Fatal("tab switches to LEFT")
	}
	send(a, key("enter"))
	l := topTable(t, a)
	if l.err != nil || l.total != 1010 {
		t.Fatalf("left join total = %d (%v)", l.total, l.err)
	}
	if !strings.Contains(screen(a), "LEFT JOIN order_items") {
		t.Fatal("status shows LEFT JOIN")
	}
	send(a, key("esc"))

	// The current filter applies to the base table before joining.
	send(a, key("ctrl+g"))
	typeText(a, "id <= 3")
	send(a, key("enter"))
	send(a, key("J"), key("enter"))
	f := topTable(t, a)
	if f.err != nil || len(f.grid.rows) != 6 || !strings.Contains(screen(a), "(orders WHERE id <= 3) orders") {
		t.Fatalf("filtered join: %d rows, %v", len(f.grid.rows), f.err)
	}

	// RIGHT and FULL OUTER work too.
	for _, kind := range []string{"RIGHT", "FULL OUTER"} {
		send(a, key("esc"), key("esc"))
		send(a, key("J"))
		for !strings.Contains(screen(a), "join · "+kind) {
			send(a, key("tab"))
		}
		send(a, key("enter"))
		if v := topTable(t, a); v.err != nil || v.join.steps[0].kind != kind {
			t.Fatalf("%s join: %v", kind, v.err)
		}
		send(a, key("ctrl+g"))
		typeText(a, "id <= 3")
		send(a, key("enter"))
	}
}

func TestJoinUnavailable(t *testing.T) {
	a := newApp(t)
	send(a, key("ctrl+e"))
	typeText(a, "SELECT 1 AS x")
	send(a, key("ctrl+r"))
	send(a, key("J"))
	if a.finder != nil || !strings.Contains(screen(a), "joins start from a table") {
		t.Fatal("joins need a table")
	}
	send(a, key("esc"))
	openTable(t, a, "users")
	send(a, key("J"))
	if a.finder == nil || a.finder.items[0].name != "order_items" {
		t.Fatal("users is referenced by order_items")
	}
}
