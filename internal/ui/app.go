// Package ui implements the dbex terminal interface.
package ui

import (
	"context"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/antonholscher/dbex/internal/db"
)

const pageSize = 200

type tab struct {
	stack []view

	jumps   []jump // jump list (ctrl+o / ctrl+i)
	jumpIdx int    // position in jumps; len(jumps) when not browsing
}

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

	count   int    // vim count prefix being typed, e.g. 12 in "12j"
	pending string // first key of a two-key command ("g", "z")

	width, height int

	colCache   map[string]*colEntry
	fks        []db.ForeignKey
	fksErr     error
	fksLoaded  bool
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

func (a *App) Init() tea.Cmd {
	return tea.Batch(a.loadTables(), a.loadAllColumns(), a.loadForeignKeys())
}

func (a *App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		a.width, a.height = msg.Width, msg.Height
		return a, nil

	case tablesMsg:
		a.tables, a.tablesErr = msg.tables, msg.err
		if a.finder != nil {
			if a.finder.kind == finderTables {
				a.finder.setItems(a.tableItems(), false)
			}
			return a, a.previewCmd()
		}
		return a, nil

	case columnsMsg:
		a.colCache[msg.key] = &colEntry{cols: msg.cols, err: msg.err}
		return a, nil

	case fksMsg:
		a.handleFKs(msg)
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
	if v.gotoRow > 0 {
		// A "{count}G" beyond the loaded rows: keep paging until we get there.
		if len(v.grid.rows) >= v.gotoRow || !v.hasMore {
			v.grid.cursor = clamp(v.gotoRow-1, 0, max(0, len(v.grid.rows)-1))
			v.gotoRow = 0
			_, h := a.bodySize()
			v.grid.scrollRows(h)
		} else {
			v.loadingMore = true
			return tea.Batch(a.loadPage(v, len(v.grid.rows)), a.countIfNeeded(v, msg.offset))
		}
	}
	return a.countIfNeeded(v, msg.offset)
}

// countIfNeeded starts the total row count after the first page arrives.
func (a *App) countIfNeeded(v *tableView, offset int) tea.Cmd {
	if offset == 0 {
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
	a.recordJump()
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
		tv.discarded = true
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

func (a *App) tableItems() []finderItem {
	items := make([]finderItem, len(a.tables))
	for i, t := range a.tables {
		items[i] = finderItem{name: a.conn.DisplayName(t)}
		if t.Type != "table" {
			items[i].tag = t.Type
		}
	}
	return items
}

func (a *App) openFinder(newTab bool) tea.Cmd {
	a.finder = newFinder(finderTables, "tables", "search tables…", a.tableItems())
	a.finder.newTab = newTab
	return a.previewCmd()
}

// columnItems lists v's columns in display order, hidden ones included.
func columnItems(v *tableView) ([]finderItem, []int) {
	g := &v.grid
	items := make([]finderItem, len(g.order))
	idx := make([]int, len(g.order))
	for i, c := range g.order {
		typ := ""
		if c < len(g.types) {
			typ = g.types[c]
		}
		items[i] = finderItem{name: g.cols[c], tag: typ}
		if g.hidden[c] {
			items[i].tag = strings.TrimSpace(typ + "  hidden")
			items[i].dim = true
		}
		idx[i] = c
	}
	return items, idx
}

// openColumnPicker lists the columns of v to jump to, show or hide.
func (a *App) openColumnPicker(v *tableView) {
	items, idx := columnItems(v)
	f := newFinder(finderColumns, "columns", "search columns…", items)
	f.target, f.colIdx = v, idx
	f.footer = keyHints("enter", "jump (and show)", "tab", "show / hide", "esc", "close")
	// Start on the current column.
	for i, m := range f.matches {
		if idx[m.idx] == v.grid.dc() {
			f.cursor = i
		}
	}
	a.finder = f
}

func (a *App) previewCmd() tea.Cmd {
	if a.finder == nil || a.finder.kind != finderTables {
		return nil
	}
	if i, ok := a.finder.selected(); ok && i < len(a.tables) {
		return a.loadColumns(a.tables[i])
	}
	return nil
}

func addHistory(h []string, s string) []string {
	if s == "" || (len(h) > 0 && h[len(h)-1] == s) {
		return h
	}
	return append(h, s)
}
