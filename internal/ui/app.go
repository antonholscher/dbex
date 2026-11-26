// Package ui implements the dbex terminal interface.
package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/antonholscher/dbex/internal/db"
	"github.com/charmbracelet/x/ansi"
)

const pageSize = 200

type tab struct{ stack []view }

func (t *tab) top() view { return t.stack[len(t.stack)-1] }

type colEntry struct {
	cols    []db.Column
	err     error
	loading bool
}

// App is the root Bubble Tea model.
type App struct {
	conn      *db.Conn
	tables    []db.Table
	tablesErr error

	tabs   []*tab
	active int

	finder      *finder
	prompt      *prompt
	editor      *editor
	help        bool
	confirmQuit bool

	width, height int

	colCache   map[string]*colEntry
	whereHist  []string
	searchHist []string
	sqlHist    []string
	sqlDraft   string

	flash    string
	flashErr bool
	flashID  int
}

// New creates the application for an open connection.
func New(conn *db.Conn) *App {
	a := &App{conn: conn, colCache: map[string]*colEntry{}, width: 100, height: 30}
	a.tabs = []*tab{a.newTab()}
	return a
}

func (a *App) newTab() *tab { return &tab{stack: []view{&welcomeView{app: a}}} }

func (a *App) cur() *tab { return a.tabs[a.active] }

// ---------------------------------------------------------------------------
// messages

type tablesMsg struct {
	tables []db.Table
	err    error
}

type columnsMsg struct {
	key  string
	cols []db.Column
	err  error
}

type pageMsg struct {
	v      *tableView
	gen    int
	offset int
	res    *db.Result
	err    error
}

type countMsg struct {
	v   *tableView
	gen int
	n   int64
	err error
}

type flashClearMsg struct{ id int }

type allColumnsMsg struct {
	cols map[string][]db.Column
	err  error
}

// ---------------------------------------------------------------------------
// commands

func (a *App) loadTables() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		ts, err := a.conn.Tables(ctx)
		if ts == nil && err == nil {
			ts = []db.Table{}
		}
		return tablesMsg{ts, err}
	}
}

func tableKey(t db.Table) string { return t.Key() }

// loadAllColumns fetches every table's columns in one query, for completion
// in the SQL editor and instant previews in the finder.
func (a *App) loadAllColumns() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cols, err := a.conn.AllColumns(ctx)
		return allColumnsMsg{cols, err}
	}
}

func (a *App) loadColumns(t db.Table) tea.Cmd {
	key := tableKey(t)
	if _, ok := a.colCache[key]; ok {
		return nil
	}
	a.colCache[key] = &colEntry{loading: true}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cols, err := a.conn.Columns(ctx, t)
		return columnsMsg{key, cols, err}
	}
}

func (a *App) loadPage(v *tableView, offset int) tea.Cmd {
	gen := v.gen
	q := v.execQuery(a.conn)
	paged := v.filterable()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	v.cancel = cancel
	return func() tea.Msg {
		defer cancel()
		var (
			res *db.Result
			err error
		)
		switch {
		case paged:
			res, err = a.conn.Page(ctx, q, pageSize, offset)
		case db.ReturnsRows(q):
			res, err = a.conn.Exec(ctx, q, 10000)
		default:
			start := time.Now()
			r, e := a.conn.DB.ExecContext(ctx, q)
			err = e
			if e == nil {
				n, _ := r.RowsAffected()
				res = &db.Result{Affected: n, Duration: time.Since(start)}
			}
		}
		return pageMsg{v: v, gen: gen, offset: offset, res: res, err: err}
	}
}

func (a *App) loadCount(v *tableView) tea.Cmd {
	gen := v.gen
	q := a.conn.CountQuery(v.from(a.conn), v.fullWhere(a.conn))
	v.totalState = 1
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		n, err := a.conn.Count(ctx, q)
		return countMsg{v: v, gen: gen, n: n, err: err}
	}
}

func (a *App) setFlash(msg string, isErr bool) tea.Cmd {
	a.flash = msg
	a.flashErr = isErr
	a.flashID++
	id := a.flashID
	return tea.Tick(3*time.Second, func(time.Time) tea.Msg { return flashClearMsg{id} })
}

// ---------------------------------------------------------------------------
// tea.Model

func (a *App) Init() tea.Cmd { return tea.Batch(a.loadTables(), a.loadAllColumns()) }

func (a *App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		a.width, a.height = msg.Width, msg.Height
		return a, nil

	case tablesMsg:
		a.tables, a.tablesErr = msg.tables, msg.err
		if a.finder != nil {
			a.finder.setTables(a.conn, a.tables)
			return a, a.previewCmd()
		}
		return a, nil

	case columnsMsg:
		a.colCache[msg.key] = &colEntry{cols: msg.cols, err: msg.err}
		return a, nil

	case allColumnsMsg:
		for k, cols := range msg.cols {
			if e := a.colCache[k]; e == nil || e.loading {
				a.colCache[k] = &colEntry{cols: cols}
			}
		}
		return a, nil

	case pageMsg:
		return a, a.handlePage(msg)

	case countMsg:
		if msg.gen == msg.v.gen {
			if msg.err != nil {
				msg.v.totalState = 3
			} else {
				msg.v.total = msg.n
				msg.v.totalState = 2
				msg.v.grid.total = msg.n
			}
		}
		return a, nil

	case flashClearMsg:
		if msg.id == a.flashID {
			a.flash = ""
		}
		return a, nil

	case tea.KeyPressMsg:
		return a, a.handleKey(msg)

	case tea.PasteMsg:
		return a, a.handlePaste(msg)
	}
	return a, nil
}

func (a *App) handlePage(msg pageMsg) tea.Cmd {
	v := msg.v
	if msg.gen != v.gen {
		return nil
	}
	v.loading, v.loadingMore = false, false
	if msg.err != nil {
		if msg.offset > 0 {
			return a.setFlash("loading more rows failed: "+msg.err.Error(), true)
		}
		if v.origin != nil && a.isTop(v) && !v.loaded {
			// Failed query from a prompt or the editor: step back and let
			// the user fix it.
			a.pop()
			if v.origin.editor {
				a.openEditor(v.origin.text)
				a.editor.err = msg.err
				return nil
			}
			target, _ := a.cur().top().(*tableView)
			if target == nil {
				target = v
			}
			a.openPrompt(v.origin.kind, target, v.origin.text)
			a.prompt.err = msg.err
			return nil
		}
		v.err = msg.err
		v.loaded = true
		return nil
	}
	res := msg.res
	if msg.offset == 0 {
		v.err = nil
		v.loaded = true
		v.dur = res.Duration
		v.affected = res.Affected
		v.noColumns = len(res.Columns) == 0
		v.origin = nil
		v.grid.setColumns(res.Columns, res.Types)
	}
	v.grid.appendRows(res.Rows)
	v.hasMore = res.HasMore
	if v.grid.cursor >= len(v.grid.rows) {
		v.grid.cursor = max(0, len(v.grid.rows)-1)
	}
	if msg.offset == 0 {
		if v.noColumns && !v.hasTable {
			// DDL/DML may have changed the schema.
			return a.loadTables()
		}
		if !v.hasMore {
			v.total = int64(len(v.grid.rows))
			v.totalState = 2
			v.grid.total = v.total
		} else if v.filterable() {
			return a.loadCount(v)
		}
	}
	return nil
}

func (a *App) isTop(v view) bool {
	for _, t := range a.tabs {
		if t.top() == v {
			return true
		}
	}
	return false
}

func (a *App) push(v view) {
	t := a.cur()
	t.stack = append(t.stack, v)
}

func (a *App) pop() {
	t := a.cur()
	if len(t.stack) > 1 {
		discard(t.top())
		t.stack = t.stack[:len(t.stack)-1]
	}
}

// discard stops any in-flight work for a view that is being thrown away.
func discard(v view) {
	if tv, ok := v.(*tableView); ok {
		tv.gen++
		if tv.cancel != nil {
			tv.cancel()
		}
	}
}

func (a *App) closeTab() {
	for _, v := range a.cur().stack {
		discard(v)
	}
	if len(a.tabs) == 1 {
		a.tabs[0] = a.newTab()
		return
	}
	a.tabs = append(a.tabs[:a.active], a.tabs[a.active+1:]...)
	if a.active >= len(a.tabs) {
		a.active = len(a.tabs) - 1
	}
}

// bodySize is the area available to the active view.
func (a *App) bodySize() (int, int) {
	h := a.height - 3
	if a.prompt != nil && a.prompt.err != nil {
		h--
	}
	return a.width, max(1, h)
}

func (a *App) openTable(t db.Table) tea.Cmd {
	v := &tableView{table: t, hasTable: true, name: a.conn.DisplayName(t), loading: true}
	a.push(v)
	return a.loadPage(v, 0)
}

func (a *App) openPrompt(kind promptKind, target *tableView, value string) {
	if kind == promptWhere {
		from := "(…)"
		if target.hasTable {
			from = a.conn.QualifiedName(target.table)
		}
		prefix := "SELECT * FROM " + from + " WHERE"
		a.prompt = newPrompt(kind, prefix, value, target, a.whereHist)
		return
	}
	name := target.name
	if !target.hasTable {
		name = "query"
	}
	a.prompt = newPrompt(kind, "search "+name+":", value, target, a.searchHist)
	a.prompt.prevHighlight = target.grid.highlight
	target.grid.highlight = value
}

func (a *App) openEditor(value string) {
	a.editor = newEditor(value, a.sqlHist)
}

func (a *App) openFinder(newTab bool) tea.Cmd {
	a.finder = newFinder(a.conn, a.tables, newTab)
	return a.previewCmd()
}

func (a *App) previewCmd() tea.Cmd {
	if a.finder == nil {
		return nil
	}
	if t, ok := a.finder.selected(); ok {
		return a.loadColumns(t)
	}
	return nil
}

func addHistory(h []string, s string) []string {
	if s == "" || (len(h) > 0 && h[len(h)-1] == s) {
		return h
	}
	return append(h, s)
}

// ---------------------------------------------------------------------------
// keys

func (a *App) handleKey(msg tea.KeyPressMsg) tea.Cmd {
	k := msg.String()
	if k == "ctrl+c" {
		return tea.Quit
	}
	if a.finder != nil {
		return a.finderKey(msg)
	}
	if a.prompt != nil {
		return a.promptKey(msg)
	}
	if a.editor != nil {
		return a.editorKey(msg)
	}
	if a.confirmQuit {
		switch k {
		case "y", "Y", "enter", "q":
			return tea.Quit
		}
		a.confirmQuit = false
		return nil
	}
	if rs := []rune(msg.Text); len(rs) > 1 && msg.Mod == 0 {
		// Fast typing / key repeat can deliver several runes in one message;
		// handle them as individual key presses.
		var cmds []tea.Cmd
		for _, r := range rs {
			cmds = append(cmds, a.handleKey(tea.KeyPressMsg{Code: r, Text: string(r)}))
		}
		return tea.Batch(cmds...)
	}
	if a.help {
		if k == "esc" || k == "?" || k == "q" || k == "enter" {
			a.help = false
		}
		return nil
	}

	switch k {
	case "ctrl+p":
		return a.openFinder(false)
	case "ctrl+t":
		a.tabs = append(a.tabs, a.newTab())
		a.active = len(a.tabs) - 1
		return a.openFinder(true)
	case "ctrl+w":
		a.closeTab()
		return nil
	case "tab", "ctrl+right", "alt+right", "]":
		a.active = (a.active + 1) % len(a.tabs)
		return nil
	case "shift+tab", "ctrl+left", "alt+left", "[":
		a.active = (a.active + len(a.tabs) - 1) % len(a.tabs)
		return nil
	case "ctrl+1", "ctrl+2", "ctrl+3", "ctrl+4", "ctrl+5", "ctrl+6", "ctrl+7", "ctrl+8", "ctrl+9",
		"alt+1", "alt+2", "alt+3", "alt+4", "alt+5", "alt+6", "alt+7", "alt+8", "alt+9":
		n, _ := strconv.Atoi(k[len(k)-1:])
		if n-1 < len(a.tabs) {
			a.active = n - 1
		}
		return nil
	case "q":
		a.confirmQuit = true
		return nil
	case "?":
		a.help = true
		return nil
	case ":", "ctrl+e":
		a.openEditor(a.sqlDraft)
		return nil
	case "esc":
		t := a.cur()
		if len(t.stack) > 1 {
			a.pop()
			return nil
		}
		if len(a.tabs) > 1 {
			a.closeTab()
			return nil
		}
		return a.setFlash("press q to quit", false)
	}

	switch v := a.cur().top().(type) {
	case *tableView:
		return a.tableKey(v, msg)
	case *recordView:
		return a.recordKey(v, msg)
	}
	return nil
}

func (a *App) finderKey(msg tea.KeyPressMsg) tea.Cmd {
	f := a.finder
	switch msg.String() {
	case "esc":
		a.finder = nil
		if f.newTab && len(a.cur().stack) == 1 && len(a.tabs) > 1 {
			a.closeTab()
		}
		return nil
	case "enter":
		t, ok := f.selected()
		if !ok {
			return nil
		}
		a.finder = nil
		return a.openTable(t)
	}
	cmd := f.update(msg)
	return tea.Batch(cmd, a.previewCmd())
}

func (a *App) promptKey(msg tea.KeyPressMsg) tea.Cmd {
	p := a.prompt
	switch msg.String() {
	case "esc":
		a.prompt = nil
		if p.kind == promptSearch {
			p.target.grid.highlight = p.prevHighlight
		}
		return nil
	case "enter":
		val := p.value()
		a.prompt = nil
		src := p.target
		if p.kind == promptSearch {
			src.grid.highlight = p.prevHighlight
			a.searchHist = addHistory(a.searchHist, val)
			if val == "" || val == src.search {
				return nil
			}
			v := a.derive(src)
			v.search, v.searchCols, v.grid.highlight = val, src.grid.cols, val
			v.origin = &promptOrigin{kind: promptSearch, text: val}
			a.push(v)
			return a.loadPage(v, 0)
		}
		a.whereHist = addHistory(a.whereHist, val)
		if val == strings.TrimSpace(src.where) {
			return nil // nothing changed
		}
		v := a.derive(src)
		v.where = val
		v.origin = &promptOrigin{kind: promptWhere, text: val}
		a.push(v)
		return a.loadPage(v, 0)
	}
	cmd := p.update(msg)
	if p.kind == promptSearch {
		// Highlight matches in the loaded rows while typing.
		p.target.grid.highlight = p.value()
	}
	return cmd
}

// derive creates a new view over the same relation as src (keeping its
// WHERE clause and sort) to be pushed on top of it.
func (a *App) derive(src *tableView) *tableView {
	v := &tableView{
		table: src.table, hasTable: src.hasTable, name: src.name, rawSQL: src.rawSQL,
		where: src.where, search: src.search, searchCols: src.searchCols, loading: true,
	}
	v.grid.sortCol, v.grid.sortDesc = src.grid.sortCol, src.grid.sortDesc
	v.grid.highlight = src.search
	return v
}

func (a *App) editorKey(msg tea.KeyPressMsg) tea.Cmd {
	e := a.editor
	k := msg.String()
	if k != "tab" {
		e.cands = nil
	}
	switch k {
	case "esc":
		a.sqlDraft = e.value()
		a.editor = nil
		return nil
	case "ctrl+r", "ctrl+enter", "alt+enter", "f5":
		return a.runEditor()
	case "enter":
		if strings.HasSuffix(strings.TrimSpace(e.value()), ";") {
			return a.runEditor()
		}
	case "tab":
		a.complete(e)
		return nil
	case "ctrl+up", "alt+up":
		e.history(-1)
		return nil
	case "ctrl+down", "alt+down":
		e.history(1)
		return nil
	case "ctrl+l":
		e.ta.SetValue("")
		e.err = nil
		return nil
	}
	return e.update(msg)
}

func (a *App) runEditor() tea.Cmd {
	e := a.editor
	q := e.statement()
	if q == "" {
		return nil
	}
	text := e.value()
	a.sqlHist = addHistory(a.sqlHist, strings.TrimSpace(text))
	a.sqlDraft = text
	a.editor = nil
	v := &tableView{rawSQL: q, loading: true, origin: &promptOrigin{editor: true, text: text}}
	a.push(v)
	return a.loadPage(v, 0)
}

func (a *App) maybeLoadMore(v *tableView) tea.Cmd {
	_, h := a.bodySize()
	if v.hasMore && !v.loadingMore && v.grid.cursor >= len(v.grid.rows)-h {
		v.loadingMore = true
		return a.loadPage(v, len(v.grid.rows))
	}
	return nil
}

func (a *App) tableKey(v *tableView, msg tea.KeyPressMsg) tea.Cmd {
	w, h := a.bodySize()
	g := &v.grid
	page := max(1, g.bodyHeight(h)-1)
	switch msg.String() {
	case "up", "k":
		g.moveRow(-1, h)
	case "down", "j":
		g.moveRow(1, h)
	case "left", "h":
		g.moveCol(-1, w)
	case "right", "l":
		g.moveCol(1, w)
	case "pgup", "ctrl+u", "ctrl+b":
		g.moveRow(-page, h)
	case "pgdown", "ctrl+d", "ctrl+f", "space":
		g.moveRow(page, h)
	case "home", "g":
		g.moveRow(-len(g.rows), h)
	case "end", "G":
		g.moveRow(len(g.rows), h)
	case "0", "^":
		g.moveCol(-len(g.cols), w)
	case "$":
		g.moveCol(len(g.cols), w)
	case "ctrl+g":
		if !v.filterable() {
			return a.setFlash("this statement cannot be filtered", false)
		}
		a.openPrompt(promptWhere, v, v.where)
		return nil
	case "/":
		if !v.filterable() || !v.loaded || v.err != nil {
			return a.setFlash("this result cannot be searched", false)
		}
		a.openPrompt(promptSearch, v, v.search)
		return nil
	case "n", "N":
		dir := 1
		if msg.String() == "N" {
			dir = -1
		}
		found, wrapped := g.findMatch(dir)
		g.scrollRows(h)
		g.scrollCols(w)
		switch {
		case g.highlight == "":
			return a.setFlash("no search — press / to search", false)
		case !found:
			return a.setFlash("no matches in the loaded rows", true)
		case wrapped:
			return tea.Batch(a.setFlash("search wrapped", false), a.maybeLoadMore(v))
		}
	case "enter":
		if len(g.rows) == 0 {
			return nil
		}
		a.push(a.newRecordView(v, g.cursor))
		return nil
	case "s":
		if !v.filterable() || len(g.cols) == 0 {
			return nil
		}
		col := g.cols[g.col]
		switch {
		case g.sortCol != col:
			g.sortCol, g.sortDesc = col, false
		case !g.sortDesc:
			g.sortDesc = true
		default:
			g.sortCol, g.sortDesc = "", false
		}
		g.cursor, g.rowOff = 0, 0
		return a.reload(v)
	case "r", "ctrl+r":
		return a.reload(v)
	case "y":
		if c, ok := g.current(); ok {
			return a.copy(c)
		}
	case "Y":
		if g.cursor < len(g.rows) {
			return a.copyText(rowJSON(g.cols, g.rows[g.cursor]), "row")
		}
	case "w":
		g.toggleWide()
	case "e":
		// Open the current query in the SQL prompt for editing.
		q := v.displayQuery(a.conn)
		if v.search != "" {
			q = v.execQuery(a.conn)
		}
		a.openEditor(q)
		return nil
	}
	return a.maybeLoadMore(v)
}

func (a *App) reload(v *tableView) tea.Cmd {
	v.gen++
	v.loading = true
	v.err = nil
	v.totalState = 0
	return a.loadPage(v, 0)
}

func (a *App) copy(c db.Cell) tea.Cmd {
	if c.Null {
		return a.copyText("NULL", "value")
	}
	return a.copyText(c.Val, "value")
}

// copyText puts s on the system clipboard using OSC 52, which works in most
// modern terminals (and over SSH).
func (a *App) copyText(s, what string) tea.Cmd {
	return tea.Batch(tea.SetClipboard(s),
		a.setFlash(fmt.Sprintf("copied %s to clipboard (%d bytes)", what, len(s)), false))
}

// rowJSON renders a row as a JSON object, keeping column order.
func rowJSON(cols []string, row []db.Cell) string {
	var b strings.Builder
	b.WriteString("{")
	for i, c := range cols {
		if i > 0 {
			b.WriteString(", ")
		}
		k, _ := json.Marshal(c)
		b.Write(k)
		b.WriteString(": ")
		switch {
		case row[i].Null:
			b.WriteString("null")
		case json.Valid([]byte(row[i].Val)) && row[i].Val != "" && strings.TrimSpace(row[i].Val) == row[i].Val:
			b.WriteString(row[i].Val) // numbers, booleans, JSON documents
		default:
			v, _ := json.Marshal(row[i].Val)
			b.Write(v)
		}
	}
	b.WriteString("}")
	return b.String()
}

func (a *App) newRecordView(src *tableView, row int) *recordView {
	name := src.name
	if !src.hasTable {
		name = "row"
	}
	return &recordView{
		name: name, rowNum: row + 1, cols: src.grid.cols, types: src.grid.types,
		row: src.grid.rows[row], cursor: src.grid.col, src: src, term: src.grid.highlight,
	}
}

func (a *App) recordKey(r *recordView, msg tea.KeyPressMsg) tea.Cmd {
	w, h := a.bodySize()
	switch msg.String() {
	case "up", "k":
		r.move(-1, w, h)
	case "down", "j":
		r.move(1, w, h)
	case "pgup", "ctrl+u":
		r.move(-10, w, h)
	case "pgdown", "ctrl+d", "space":
		r.move(10, w, h)
	case "home", "g":
		r.move(-len(r.cols), w, h)
	case "end", "G":
		r.move(len(r.cols), w, h)
	case "left", "h", "right", "l":
		// Previous / next row of the underlying result.
		delta := 1
		if s := msg.String(); s == "left" || s == "h" {
			delta = -1
		}
		src := r.src
		n := r.rowNum - 1 + delta
		if n < 0 || n >= len(src.grid.rows) {
			return nil
		}
		src.grid.cursor = n
		r.rowNum = n + 1
		r.row = src.grid.rows[n]
		return a.maybeLoadMore(src)
	case "y":
		if r.cursor < len(r.row) {
			return a.copy(r.row[r.cursor])
		}
	case "Y":
		return a.copyText(rowJSON(r.cols, r.row), "row")
	}
	return nil
}

// ---------------------------------------------------------------------------
// rendering

func (a *App) View() tea.View {
	v := tea.NewView(a.render())
	v.AltScreen = true
	v.WindowTitle = "dbex · " + a.conn.Label
	return v
}

func (a *App) render() string {
	if a.width == 0 {
		return ""
	}
	w, h := a.bodySize()
	top := a.cur().top()

	body := padBlock(top.render(w, h), w, h)
	screen := a.renderTabBar() + "\n" + body + "\n"
	if a.prompt != nil {
		screen += a.prompt.render(a.width) + "\n"
	} else {
		screen += a.renderStatus(top) + "\n"
	}
	screen += a.renderKeys(top)

	switch {
	case a.finder != nil:
		fb := a.finder.render(a.width, a.height, a.tables == nil, a.renderPreview)
		screen = overlayCenter(dim(screen), fb, a.width, a.height)
	case a.editor != nil:
		screen = overlayCenter(dim(screen), a.editor.render(a.width, a.height), a.width, a.height)
	case a.help:
		screen = overlayCenter(dim(screen), renderHelp(), a.width, a.height)
	case a.confirmQuit:
		box := sBox.Padding(1, 3).Render(sTitle.Render("Quit dbex?") + "\n\n" +
			keyHints("y", "yes", "n", "no"))
		screen = overlayCenter(dim(screen), box, a.width, a.height)
	}
	return padBlock(screen, a.width, a.height)
}

func (a *App) renderTabBar() string {
	var b strings.Builder
	b.WriteString(sBrand.Render("dbex"))
	b.WriteString(" ")
	for i, t := range a.tabs {
		label := sTabNum.Render(strconv.Itoa(i+1)) + " " + ansi.Truncate(t.top().title(), 24, "…")
		if i == a.active {
			b.WriteString(sTabActive.Render(label))
		} else {
			b.WriteString(sTabInactive.Render(label))
		}
	}
	left := b.String()
	right := sConn.Render(a.conn.Label + " ")
	gap := a.width - ansi.StringWidth(left) - ansi.StringWidth(right)
	if gap < 1 {
		return padBlock(left, a.width, 1)
	}
	return left + strings.Repeat(" ", gap) + right
}

func humanInt(n int64) string {
	s := strconv.FormatInt(n, 10)
	if len(s) <= 3 {
		return s
	}
	var b strings.Builder
	pre := len(s) % 3
	if pre > 0 {
		b.WriteString(s[:pre])
	}
	for i := pre; i < len(s); i += 3 {
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	return b.String()
}

func fmtDur(d time.Duration) string {
	switch {
	case d < time.Millisecond:
		return fmt.Sprintf("%dµs", d.Microseconds())
	case d < time.Second:
		return fmt.Sprintf("%dms", d.Milliseconds())
	default:
		return fmt.Sprintf("%.2fs", d.Seconds())
	}
}

func (a *App) renderStatus(top view) string {
	var left, right string
	switch v := top.(type) {
	case *tableView:
		left = highlightSQL(v.displayQuery(a.conn))
		if v.search != "" {
			left += sMuted.Render("  search ") + sMatch.Render(fmt.Sprintf("%q", v.search))
		}
		var parts []string
		if v.loaded && !v.noColumns && v.err == nil {
			g := &v.grid
			total := "?"
			switch {
			case v.totalState == 2:
				total = humanInt(v.total)
			case v.totalState == 1:
				total = "…"
			case v.hasMore:
				total = humanInt(int64(len(g.rows))) + "+"
			}
			row := 0
			if len(g.rows) > 0 {
				row = g.cursor + 1
			}
			parts = append(parts,
				fmt.Sprintf("row %s/%s", humanInt(int64(row)), total),
				fmt.Sprintf("col %d/%d", g.col+1, len(g.cols)))
		}
		if v.loading || v.loadingMore {
			parts = append(parts, "loading…")
		} else if v.loaded && v.err == nil {
			parts = append(parts, fmtDur(v.dur))
		}
		right = sStatus.Render(strings.Join(parts, " · "))
	case *recordView:
		left = sTitle.Render(v.title()) + sMuted.Render(fmt.Sprintf(" — %d fields", len(v.cols)))
		right = sStatus.Render(fmt.Sprintf("field %d/%d", v.cursor+1, len(v.cols)))
	default:
		left = sMuted.Render("")
	}
	if a.flash != "" {
		st := sOK
		if a.flashErr {
			st = sError
		}
		right = st.Render(a.flash)
	}
	left = " " + left
	rw := ansi.StringWidth(right)
	maxLeft := a.width - rw - 3
	if ansi.StringWidth(left) > maxLeft {
		left = ansi.Truncate(left, max(0, maxLeft), "…")
	}
	gap := a.width - ansi.StringWidth(left) - rw - 1
	return padBlock(left+strings.Repeat(" ", max(1, gap))+right+" ", a.width, 1)
}

func keyHints(pairs ...string) string {
	var parts []string
	for i := 0; i+1 < len(pairs); i += 2 {
		parts = append(parts, sHelpKey.Render(pairs[i])+" "+sHelpDesc.Render(pairs[i+1]))
	}
	return strings.Join(parts, sMuted.Render("  ·  "))
}

func (a *App) renderKeys(top view) string {
	var s string
	switch {
	case a.finder != nil:
		s = keyHints("↑↓", "select", "enter", "open", "esc", "cancel")
	case a.editor != nil:
		s = keyHints("ctrl+r", "run", "tab", "complete", "esc", "close")
	case a.prompt != nil && a.prompt.kind == promptSearch:
		s = keyHints("enter", "search all rows", "↑↓", "history", "esc", "cancel")
	case a.prompt != nil:
		s = keyHints("enter", "run", "↑↓", "history", "esc", "cancel")
	default:
		switch top.(type) {
		case *tableView:
			if v := top.(*tableView); v.grid.highlight != "" {
				s = keyHints("n/N", "next/prev match", "/", "search", "ctrl+g", "where", "enter", "row", "esc", "back", "?", "help")
			} else {
				s = keyHints("ctrl+p", "tables", "/", "search", "ctrl+g", "where", "ctrl+e", "sql", "s", "sort", "ctrl+t", "new tab", "esc", "back", "?", "help")
			}
		case *recordView:
			s = keyHints("↑↓", "fields", "←→", "prev/next row", "y", "copy", "esc", "back")
		default:
			s = keyHints("ctrl+p", "open table", "ctrl+e", "sql editor", "ctrl+t", "new tab", "?", "help", "q", "quit")
		}
	}
	return padBlock(" "+s, a.width, 1)
}

func (a *App) renderPreview(t db.Table, w, h int) string {
	var b strings.Builder
	b.WriteString(sTitle.Render(a.conn.DisplayName(t)) + sMuted.Render("  "+t.Type) + "\n\n")
	e := a.colCache[tableKey(t)]
	switch {
	case e == nil || e.loading:
		b.WriteString(sMuted.Render("loading columns…"))
	case e.err != nil:
		b.WriteString(sError.Render(e.err.Error()))
	default:
		nameW := 0
		for _, c := range e.cols {
			nameW = max(nameW, ansi.StringWidth(c.Name))
		}
		nameW = min(nameW, w/2)
		for i, c := range e.cols {
			if i >= h-3 {
				b.WriteString(sMuted.Render(fmt.Sprintf("… %d more", len(e.cols)-i)))
				break
			}
			name := ansi.Truncate(c.Name, nameW, "…")
			name += strings.Repeat(" ", nameW-ansi.StringWidth(name))
			flags := ""
			if c.PK {
				flags = sPK.Render(" PK")
			} else if c.NotNull {
				flags = sMuted.Render(" not null")
			}
			line := sText.Render(name) + "  " + sSubtle.Render(strings.ToLower(c.Type)) + flags
			b.WriteString(ansi.Truncate(line, w, "…") + "\n")
		}
	}
	return b.String()
}

func renderHelp() string {
	sections := []struct {
		title string
		keys  [][2]string
	}{
		{"Global", [][2]string{
			{"ctrl+p", "fuzzy-find a table"},
			{"ctrl+t", "new tab"},
			{"ctrl+w", "close tab"},
			{"tab / shift+tab", "next / previous tab"},
			{"ctrl+1…9", "jump to tab (alt+1…9 also works)"},
			{"ctrl+e / :", "SQL editor (joins, anything)"},
			{"esc", "go back one step"},
			{"q", "quit (asks first)"},
		}},
		{"Table", [][2]string{
			{"↑↓←→ / hjkl", "move"},
			{"pgup / pgdn", "page up / down"},
			{"g / G", "first / last row"},
			{"0 / $", "first / last column"},
			{"/", "quick search in every column"},
			{"n / N", "next / previous match"},
			{"ctrl+g", "filter with a WHERE clause"},
			{"s", "sort by column (asc → desc → off)"},
			{"enter", "show row details"},
			{"y / Y", "copy cell / row as JSON"},
			{"w", "widen / narrow column"},
			{"e", "edit query as SQL"},
			{"r", "refresh"},
		}},
	}
	var b strings.Builder
	for i, s := range sections {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(sTitle.Render(s.title) + "\n")
		for _, k := range s.keys {
			b.WriteString(sHelpKey.Render(fmt.Sprintf("  %-16s", k[0])) + sHelpDesc.Render(k[1]) + "\n")
		}
	}
	b.WriteString("\n" + sMuted.Render("press esc to close"))
	return sBox.Padding(1, 2).Render(b.String())
}

// dim strips colours from s and renders it muted, for modal backgrounds.
func dim(s string) string {
	lines := strings.Split(s, "\n")
	st := lipgloss.NewStyle().Foreground(cBorder)
	for i, l := range lines {
		lines[i] = st.Render(ansi.Strip(l))
	}
	return strings.Join(lines, "\n")
}

// overlayCenter draws fg centred on top of bg.
func overlayCenter(bg, fg string, width, height int) string {
	fgLines := strings.Split(fg, "\n")
	fw := 0
	for _, l := range fgLines {
		fw = max(fw, ansi.StringWidth(l))
	}
	x := max(0, (width-fw)/2)
	y := max(0, (height-len(fgLines))/2)
	bgLines := strings.Split(bg, "\n")
	for i, fl := range fgLines {
		row := y + i
		if row >= len(bgLines) {
			break
		}
		bl := bgLines[row]
		left := ansi.Truncate(bl, x, "")
		if lw := ansi.StringWidth(left); lw < x {
			left += strings.Repeat(" ", x-lw)
		}
		right := ansi.TruncateLeft(bl, x+ansi.StringWidth(fl), "")
		bgLines[row] = left + "\x1b[0m" + fl + "\x1b[0m" + right
	}
	return strings.Join(bgLines, "\n")
}

// handlePaste forwards bracketed paste to whichever text input is open.
func (a *App) handlePaste(msg tea.PasteMsg) tea.Cmd {
	var cmd tea.Cmd
	switch {
	case a.finder != nil:
		a.finder.input, cmd = a.finder.input.Update(msg)
		a.finder.refilter()
		return tea.Batch(cmd, a.previewCmd())
	case a.prompt != nil:
		a.prompt.input, cmd = a.prompt.input.Update(msg)
		if a.prompt.kind == promptSearch {
			a.prompt.target.grid.highlight = a.prompt.value()
		}
	case a.editor != nil:
		cmd = a.editor.update(msg)
	}
	return cmd
}
