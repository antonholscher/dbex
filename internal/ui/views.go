package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/antonholscher/dbex/internal/db"
	"github.com/charmbracelet/x/ansi"
)

// view is one entry in a tab's navigation stack.
type view interface {
	title() string
	render(width, height int) string
}

// ---------------------------------------------------------------------------
// Table / query result view

type tableView struct {
	table    db.Table
	hasTable bool   // false for free-form SQL results
	name     string // display name of the table
	where    string
	rawSQL   string

	join *joinSpec // set for foreign-key join results (rawSQL is its SQL)

	// Quick search: rows where any of searchCols contains search.
	search     string
	searchCols []string

	grid grid

	gen         int  // bumped on reload; stale async results are dropped
	discarded   bool // left with esc; queries may have been cancelled
	gotoRow     int  // 1-based row a "{count}G" is still paging towards
	cancel      context.CancelFunc
	loading     bool
	loadingMore bool
	hasMore     bool
	loaded      bool
	err         error
	dur         time.Duration
	affected    int64
	noColumns   bool // statement returned no result set

	total      int64
	totalState int // 0 unknown, 1 counting, 2 known, 3 failed

	// When the view was created from a prompt and its first load fails, the
	// view is discarded and the prompt reopened with this text.
	origin *promptOrigin
}

type promptOrigin struct {
	kind   promptKind
	editor bool // came from the SQL editor rather than a prompt
	text   string
}

func (v *tableView) title() string {
	name := v.name
	if !v.hasTable && v.join == nil {
		name = "query"
	}
	if v.search != "" {
		return name + " /" + v.search
	}
	if v.where != "" {
		return name + "*"
	}
	return name
}

// filterable reports whether WHERE/ORDER BY can be applied to this view.
func (v *tableView) filterable() bool { return v.hasTable || db.IsSelect(v.rawSQL) }

// from returns the FROM expression for this view.
func (v *tableView) from(c *db.Conn) string {
	if v.hasTable {
		return c.QualifiedName(v.table)
	}
	return c.Subquery(v.rawSQL)
}

// fullWhere combines the WHERE clause with the quick-search condition.
func (v *tableView) fullWhere(c *db.Conn) string {
	if v.search == "" {
		return v.where
	}
	return db.AndWhere(v.where, c.SearchCondition(v.searchCols, v.search))
}

// execQuery returns the SQL that produces this view's rows (without paging).
func (v *tableView) execQuery(c *db.Conn) string {
	if !v.filterable() {
		return v.rawSQL
	}
	return c.SelectQuery(v.from(c), v.fullWhere(c), v.grid.sortCol, v.grid.sortDesc)
}

// displayQuery is the query shown in the status bar. The (long) generated
// search condition is left out; the search term is shown separately.
func (v *tableView) displayQuery(c *db.Conn) string {
	if v.join != nil && v.where == "" && v.grid.sortCol == "" {
		return v.join.display(c)
	}
	if !v.hasTable && (!v.filterable() || (v.where == "" && v.grid.sortCol == "")) {
		return v.rawSQL
	}
	from := v.from(c)
	if !v.hasTable {
		from = "(…)"
	}
	return c.SelectQuery(from, v.where, v.grid.sortCol, v.grid.sortDesc)
}

func (v *tableView) render(width, height int) string {
	switch {
	case v.err != nil:
		msg := sError.Render("Error: ") + sText.Render(v.err.Error())
		return padBlock("\n"+indent(wrapText(msg, width-4), 2), width, height)
	case !v.loaded:
		return padBlock("\n  "+sMuted.Render("Loading…"), width, height)
	case v.noColumns:
		msg := sOK.Render("✓ ") + sText.Render("Statement executed")
		if v.affected > 0 {
			msg += sMuted.Render(fmt.Sprintf(" · %d rows affected", v.affected))
		}
		return padBlock("\n  "+msg, width, height)
	}
	return v.grid.render(width, height)
}

// ---------------------------------------------------------------------------
// Record view: a single row shown vertically.

type recordView struct {
	name   string
	rowNum int
	cols   []string
	types  []string
	row    []db.Cell
	cursor int
	off    int // first visible line
	src    *tableView
	term   string // quick-search term to highlight
}

func (r *recordView) title() string { return fmt.Sprintf("%s #%d", r.name, r.rowNum) }

// layout returns all rendered lines and the starting line of each field.
func (r *recordView) layout(width int) ([]string, []int) {
	nameW, typeW := 0, 0
	for i, c := range r.cols {
		nameW = max(nameW, ansi.StringWidth(c))
		if i < len(r.types) {
			typeW = max(typeW, ansi.StringWidth(r.types[i]))
		}
	}
	nameW = min(nameW, max(10, width/4))
	typeW = min(typeW, 14)
	valW := max(10, width-nameW-typeW-8)

	lines := []string{""}
	starts := make([]int, len(r.cols))
	for i, c := range r.cols {
		starts[i] = len(lines)
		cell := r.row[i]
		var val string
		if cell.Null {
			val = sNull.Render("NULL")
		} else if cell.Val == "" {
			val = sMuted.Render("(empty)")
		} else {
			wrapped := strings.Split(wrapText(strings.ReplaceAll(prettyJSON(cell.Val), "\t", "    "), valW), "\n")
			for i, l := range wrapped {
				wrapped[i] = renderMatches(l, r.term, sText)
			}
			val = strings.Join(wrapped, "\n")
		}
		valLines := strings.Split(val, "\n")
		label := ansi.Truncate(c, nameW, "…")
		label = strings.Repeat(" ", nameW-ansi.StringWidth(label)) + label
		ptr := "  "
		ls := sHeader
		if i == r.cursor {
			ptr = sPointer.Render("▌ ")
			ls = sHeaderCur
		}
		typ := ""
		if i < len(r.types) {
			typ = ansi.Truncate(r.types[i], typeW, "…")
		}
		typ = sTypeTag.Render(typ + strings.Repeat(" ", typeW-ansi.StringWidth(typ)))
		for k, vl := range valLines {
			if k == 0 {
				lines = append(lines, ptr+ls.Render(" "+label+" ")+" "+typ+"  "+vl)
			} else {
				lines = append(lines, ptr+strings.Repeat(" ", nameW+3+typeW+2)+vl)
			}
		}
	}
	return lines, starts
}

func (r *recordView) move(delta, width, height int) {
	r.cursor = clamp(r.cursor+delta, 0, len(r.cols)-1)
	lines, starts := r.layout(width)
	start := starts[r.cursor]
	end := len(lines)
	if r.cursor+1 < len(starts) {
		end = starts[r.cursor+1]
	}
	if start < r.off {
		r.off = start
	}
	if end > r.off+height {
		r.off = max(start, end-height)
	}
}

func (r *recordView) render(width, height int) string {
	lines, _ := r.layout(width)
	if r.off > len(lines)-1 {
		r.off = max(0, len(lines)-1)
	}
	lines = lines[r.off:]
	return padBlock(strings.Join(lines, "\n"), width, height)
}

// ---------------------------------------------------------------------------
// Welcome view: the root of every tab.

type welcomeView struct{ app *App }

func (w *welcomeView) title() string { return "new tab" }

func (w *welcomeView) render(width, height int) string {
	a := w.app
	var info string
	switch {
	case a.tablesErr != nil:
		info = sError.Render("could not list tables: " + a.tablesErr.Error())
	case a.tables == nil:
		info = sMuted.Render("loading tables…")
	default:
		nt, nv := 0, 0
		for _, t := range a.tables {
			if strings.Contains(t.Type, "view") {
				nv++
			} else {
				nt++
			}
		}
		info = sSubtle.Render(plural(nt, "table") + " · " + plural(nv, "view"))
	}
	logo := lipgloss.NewStyle().Foreground(cAccent).Bold(true).Render(
		"╺┳┓┏┓ ┏━╸╻ ╻\n" +
			" ┃┃┣┻┓┣╸ ┏╋┛\n" +
			"╺┻┛┗━┛┗━╸╹ ╹")
	keys := [][2]string{
		{"ctrl+p", "open a table"},
		{"ctrl+t", "new tab"},
		{"ctrl+e", "SQL editor"},
		{"?", "all keys"},
		{"q", "quit"},
	}
	var kl []string
	for _, k := range keys {
		kl = append(kl, sHelpKey.Render(fmt.Sprintf("%8s", k[0]))+"  "+sHelpDesc.Render(fmt.Sprintf("%-14s", k[1])))
	}
	body := lipgloss.JoinVertical(lipgloss.Center,
		logo, "",
		sText.Render(a.conn.Label),
		info, "", "",
		strings.Join(kl, "\n"),
	)
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, body)
}

// ---------------------------------------------------------------------------
// helpers

func wrapText(s string, width int) string {
	if width < 1 {
		width = 1
	}
	return ansi.Wrap(s, width, " ,;")
}

func indent(s string, n int) string {
	pad := strings.Repeat(" ", n)
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = pad + lines[i]
	}
	return strings.Join(lines, "\n")
}

func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// prettyJSON indents s if it is a JSON object or array.
func prettyJSON(s string) string {
	t := strings.TrimSpace(s)
	if len(t) < 2 || !((t[0] == '{' && t[len(t)-1] == '}') || (t[0] == '[' && t[len(t)-1] == ']')) {
		return s
	}
	if !json.Valid([]byte(t)) {
		return s
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, []byte(t), "", "  "); err != nil {
		return s
	}
	return buf.String()
}
