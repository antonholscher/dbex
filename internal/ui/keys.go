package ui

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/antonholscher/dbex/internal/db"
)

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

	if k == "esc" && (a.count > 0 || a.pending != "") {
		a.count, a.pending = 0, ""
		return nil
	}
	consumed, seq := a.vimPrefix(k)
	if consumed {
		return nil
	}
	if seq != "" {
		k = seq
	}
	defer func() { a.count = 0 }()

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
	case "gt", "]", "ctrl+right", "alt+right":
		if n := a.takeCount(0); n > 0 && k == "gt" {
			// Like vim: {count}gt goes to tab {count}.
			if n <= len(a.tabs) {
				a.active = n - 1
			}
			return nil
		}
		a.active = (a.active + 1) % len(a.tabs)
		return nil
	case "gT", "[", "ctrl+left", "alt+left":
		n := a.takeCount(1)
		a.active = ((a.active-n)%len(a.tabs) + len(a.tabs)) % len(a.tabs)
		return nil
	case "ctrl+1", "ctrl+2", "ctrl+3", "ctrl+4", "ctrl+5", "ctrl+6", "ctrl+7", "ctrl+8", "ctrl+9",
		"alt+1", "alt+2", "alt+3", "alt+4", "alt+5", "alt+6", "alt+7", "alt+8", "alt+9":
		n, _ := strconv.Atoi(k[len(k)-1:])
		if n-1 < len(a.tabs) {
			a.active = n - 1
		}
		return nil
	case "ctrl+o":
		return a.jumpBack(a.takeCount(1))
	case "ctrl+i", "tab":
		// Terminals without the kitty keyboard protocol send ctrl+i as tab,
		// so (as in vim) both jump forward.
		return a.jumpForward(a.takeCount(1))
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
		return a.tableKey(v, k)
	case *recordView:
		return a.recordKey(v, k)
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
	}
	if f.kind == finderJoins {
		if cmd, ok := a.joinFinderKey(msg.String()); ok {
			return cmd
		}
	}
	switch msg.String() {
	case "enter":
		i, ok := f.selected()
		if !ok {
			return nil
		}
		a.finder = nil
		switch f.kind {
		case finderColumns:
			v, c := f.target, f.colIdx[i]
			v.grid.setHidden(c, false)
			v.grid.col = v.grid.visPos(c)
			w, _ := a.bodySize()
			v.grid.scrollCols(w)
			return nil
		default:
			if i >= len(a.tables) {
				return nil
			}
			return a.openTable(a.tables[i])
		}
	case "tab":
		if f.kind == finderColumns {
			i, ok := f.selected()
			if !ok {
				return nil
			}
			g, c := &f.target.grid, f.colIdx[i]
			if !g.setHidden(c, !g.hidden[c]) {
				return a.setFlash("can't hide the last visible column", true)
			}
			items, _ := columnItems(f.target)
			f.setItems(items, true)
			return nil
		}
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
			return a.searchFor(src, val)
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
	if len(src.grid.cols) > 0 {
		// Same relation, same columns: keep the column layout and pins.
		v.grid.layout = src.grid.exportLayout()
		v.grid.copyPins(&src.grid)
	}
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

func (a *App) tableKey(v *tableView, k string) tea.Cmd {
	w, h := a.bodySize()
	g := &v.grid
	n := a.takeCount(0) // 0: no count given
	cnt := max(1, n)
	bh := g.bodyHeight(h)
	half, page := max(1, bh/2), max(1, bh-1)
	v.gotoRow = 0 // any key cancels a pending "{count}G"

	switch k {
	case "up", "k":
		g.moveRow(-cnt, h)
	case "down", "j":
		g.moveRow(cnt, h)
	case "left", "h":
		g.moveCol(-cnt, w)
	case "right", "l":
		g.moveCol(cnt, w)
	case "ctrl+u":
		g.moveRow(-half*cnt, h)
	case "ctrl+d":
		g.moveRow(half*cnt, h)
	case "pgup", "ctrl+b":
		g.moveRow(-page*cnt, h)
	case "pgdown", "ctrl+f":
		g.moveRow(page*cnt, h)
	case "H", "shift+h", "shift+left", "L", "shift+l", "shift+right":
		// Move the current column left / right.
		dir := 1
		if k == "H" || k == "shift+h" || k == "shift+left" {
			dir = -1
		}
		for i := 0; i < cnt && g.moveColumn(dir, w); i++ {
		}
		return nil
	case "V", "shift+v":
		if !g.hideColumn() {
			return a.setFlash("can't hide the last visible column", true)
		}
		g.scrollCols(w)
		return a.setFlash(fmt.Sprintf("column hidden — %d hidden, press C to show", len(g.cols)-len(g.vis)), false)
	case "ctrl+shift+p", "J", "shift+j":
		return a.openJoinFinder(v)
	case "C", "shift+c":
		if len(g.cols) == 0 {
			return nil
		}
		a.openColumnPicker(v)
		return nil
	case "space", "shift+space":
		// Pin / unpin the cursor row. Terminals without the kitty keyboard
		// protocol send shift+space as a plain space, so both pin.
		if len(g.rows) == 0 {
			return nil
		}
		if g.togglePin() {
			g.moveRow(0, h) // the pinned band takes room: keep the cursor visible
			return a.setFlash(fmt.Sprintf("row pinned (%d)", len(g.pins)), false)
		}
		g.moveRow(0, h)
		return a.setFlash("row unpinned", false)
	case "gg", "home":
		a.recordJump()
		return a.goToRow(v, cnt)
	case "G", "end":
		a.recordJump()
		if n > 0 {
			return a.goToRow(v, n)
		}
		g.moveRow(len(g.rows), h)
	case "0", "^":
		g.moveCol(-len(g.cols), w)
	case "$":
		g.moveCol(len(g.cols), w)
	case "|":
		g.moveCol(-len(g.cols), w)
		g.moveCol(cnt-1, w)
	case "zz":
		g.rowOff = clamp(g.cursor-bh/2, 0, max(0, len(g.rows)-1))
		return nil
	case "zt":
		g.rowOff = g.cursor
		return nil
	case "zb":
		g.rowOff = max(0, g.cursor-bh+1)
		return nil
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
	case "*":
		// Like vim's *: search for the value under the cursor.
		c, ok := g.current()
		switch {
		case !ok || c.Null || c.Val == "":
			return a.setFlash("nothing to search for", false)
		case !v.filterable():
			return a.setFlash("this result cannot be searched", false)
		}
		return a.searchFor(v, c.Val)
	case "n", "N":
		dir := 1
		if k == "N" {
			dir = -1
		}
		if g.highlight == "" {
			return a.setFlash("no search — press / to search", false)
		}
		a.recordJump()
		var found, wrapped bool
		for i := 0; i < cnt; i++ {
			f, wr := g.findMatch(dir)
			found, wrapped = found || f, wrapped || wr
		}
		g.scrollRows(h)
		g.scrollCols(w)
		switch {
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
		col := g.cols[g.dc()]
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
		// Open the current query in the SQL editor.
		q := v.displayQuery(a.conn)
		if v.search != "" || v.join != nil {
			q = v.execQuery(a.conn)
		}
		a.openEditor(q)
		return nil
	}
	return a.maybeLoadMore(v)
}

// goToRow moves to the 1-based row n, paging in more rows if needed.
func (a *App) goToRow(v *tableView, n int) tea.Cmd {
	_, h := a.bodySize()
	g := &v.grid
	if n <= len(g.rows) || !v.hasMore {
		g.cursor = clamp(n-1, 0, max(0, len(g.rows)-1))
		g.scrollRows(h)
		return a.maybeLoadMore(v)
	}
	v.gotoRow = n
	if v.loadingMore {
		return nil // handlePage continues towards gotoRow
	}
	v.loadingMore = true
	return a.loadPage(v, len(g.rows))
}

// searchFor opens a quick-search view on top of src.
func (a *App) searchFor(src *tableView, term string) tea.Cmd {
	v := a.derive(src)
	v.search, v.searchCols, v.grid.highlight = term, src.grid.cols, term
	v.origin = &promptOrigin{kind: promptSearch, text: term}
	a.push(v)
	return a.loadPage(v, 0)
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
	if !src.hasTable && src.join == nil {
		name = "row"
	}
	return &recordView{
		name: name, rowNum: row + 1, cols: src.grid.cols, types: src.grid.types,
		row: src.grid.rows[row], cursor: src.grid.dc(), src: src, term: src.grid.highlight,
	}
}

func (a *App) recordKey(r *recordView, k string) tea.Cmd {
	w, h := a.bodySize()
	n := a.takeCount(0)
	cnt := max(1, n)
	switch k {
	case "up", "k":
		r.move(-cnt, w, h)
	case "down", "j":
		r.move(cnt, w, h)
	case "pgup", "ctrl+u", "ctrl+b":
		r.move(-max(1, h/2)*cnt, w, h)
	case "pgdown", "ctrl+d", "ctrl+f", "space":
		r.move(max(1, h/2)*cnt, w, h)
	case "gg", "home":
		a.recordJump()
		r.move(-len(r.cols), w, h)
		r.move(cnt-1, w, h)
	case "G", "end":
		a.recordJump()
		if n > 0 {
			r.move(-len(r.cols), w, h)
			r.move(n-1, w, h)
		} else {
			r.move(len(r.cols), w, h)
		}
	case "left", "h", "right", "l":
		// Previous / next row of the underlying result.
		delta := cnt
		if k == "left" || k == "h" {
			delta = -cnt
		}
		src := r.src
		next := clamp(r.rowNum-1+delta, 0, max(0, len(src.grid.rows)-1))
		if next == r.rowNum-1 {
			return nil
		}
		src.grid.cursor = next
		r.rowNum = next + 1
		r.row = src.grid.rows[next]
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

// handlePaste forwards bracketed paste to whichever text input is open.
func (a *App) handlePaste(msg tea.PasteMsg) tea.Cmd {
	var cmd tea.Cmd
	switch {
	case a.finder != nil:
		cmd = a.finder.update(msg)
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
