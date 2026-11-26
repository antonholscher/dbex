package ui

import (
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/antonholscher/dbex/internal/db"
	"github.com/charmbracelet/x/ansi"
)

const (
	maxColWidth  = 40
	maxDispRunes = 300
)

// grid is a scrollable, cell-addressable table renderer.
type grid struct {
	cols    []string
	types   []string
	rows    [][]db.Cell
	disp    [][]string // sanitised single-line display strings
	widths  []int      // display width per column, capped at maxColWidth
	full    []int      // uncapped content width per column
	wide    map[int]bool
	numeric []bool
	boolean []bool

	cursor, rowOff int // selected row and first visible row
	col, colOff    int // selected column and first visible column

	sortCol   string
	sortDesc  bool
	highlight string // quick-search term to highlight (case-insensitive)
	total     int64  // total row count if known (for the gutter width), else 0
}

func (g *grid) setColumns(cols, types []string) {
	g.cols = cols
	g.types = types
	g.rows = nil
	g.disp = nil
	g.widths = make([]int, len(cols))
	g.full = make([]int, len(cols))
	g.numeric = make([]bool, len(cols))
	g.boolean = make([]bool, len(cols))
	for i, c := range cols {
		g.widths[i] = ansi.StringWidth(c) + 2 // room for a sort marker
		t := ""
		if i < len(types) {
			t = types[i]
		}
		g.numeric[i] = isNumericType(t)
		g.boolean[i] = strings.HasPrefix(t, "bool")
	}
	if g.col >= len(cols) {
		g.col = max(0, len(cols)-1)
	}
	if g.colOff > g.col {
		g.colOff = g.col
	}
}

func (g *grid) appendRows(rows [][]db.Cell) {
	for _, r := range rows {
		d := make([]string, len(r))
		for i, c := range r {
			if c.Null {
				d[i] = "NULL"
			} else if i < len(g.boolean) && g.boolean[i] && (c.Val == "1" || c.Val == "0") {
				// SQLite/MySQL store booleans as integers.
				d[i] = map[string]string{"1": "true", "0": "false"}[c.Val]
			} else {
				d[i] = sanitize(c.Val)
			}
			if i < len(g.widths) {
				w := ansi.StringWidth(d[i])
				g.full[i] = max(g.full[i], w)
				if w > g.widths[i] {
					g.widths[i] = min(w, maxColWidth)
				}
			}
		}
		g.rows = append(g.rows, r)
		g.disp = append(g.disp, d)
	}
	// Columns without a known type: guess numeric from the data.
	for i := range g.cols {
		if i < len(g.types) && g.types[i] != "" {
			continue
		}
		g.numeric[i] = g.looksNumeric(i)
	}
}

func (g *grid) looksNumeric(col int) bool {
	seen := false
	for _, r := range g.rows {
		if col >= len(r) || r[col].Null {
			continue
		}
		if _, err := strconv.ParseFloat(r[col].Val, 64); err != nil {
			return false
		}
		seen = true
	}
	return seen
}

func isNumericType(t string) bool {
	t = strings.ToLower(t)
	for _, k := range []string{"int", "numeric", "decimal", "float", "double", "real", "serial", "money"} {
		if strings.Contains(t, k) {
			return !strings.Contains(t, "interval") && !strings.Contains(t, "point")
		}
	}
	return false
}

// sanitize collapses a value to a single display line.
func sanitize(s string) string {
	if len(s) > maxDispRunes*4 {
		s = s[:maxDispRunes*4]
	}
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n >= maxDispRunes {
			b.WriteRune('…')
			break
		}
		switch {
		case r == '\n':
			b.WriteString("↵")
		case r == '\r':
			continue
		case r == '\t':
			b.WriteByte(' ')
		case r < 0x20 || r == 0x7f:
			b.WriteRune('·')
		default:
			b.WriteRune(r)
		}
		n++
	}
	return b.String()
}

func (g *grid) bodyHeight(height int) int { return max(1, height-2) }

func (g *grid) moveRow(delta, height int) {
	if len(g.rows) == 0 {
		return
	}
	g.cursor = clamp(g.cursor+delta, 0, len(g.rows)-1)
	g.scrollRows(height)
}

func (g *grid) scrollRows(height int) {
	h := g.bodyHeight(height)
	if g.cursor < g.rowOff {
		g.rowOff = g.cursor
	}
	if g.cursor >= g.rowOff+h {
		g.rowOff = g.cursor - h + 1
	}
	if g.rowOff < 0 {
		g.rowOff = 0
	}
}

func (g *grid) moveCol(delta, width int) {
	if len(g.cols) == 0 {
		return
	}
	g.col = clamp(g.col+delta, 0, len(g.cols)-1)
	g.scrollCols(width)
}

func (g *grid) gutterWidth() int {
	n := int64(len(g.rows))
	if g.total > n {
		n = g.total
	}
	return len(strconv.FormatInt(max(n, 1), 10)) + 1
}

// lastFullyVisible returns the last column index that fits completely when
// rendering from column `from` in the given width.
func (g *grid) lastFullyVisible(from, width int) int {
	x := g.gutterWidth()
	last := from
	for j := from; j < len(g.cols); j++ {
		need := g.colWidth(j, width) + 3
		if x+need > width {
			break
		}
		x += need
		last = j
	}
	return last
}

// colWidth is the rendered width of column i on a screen of the given width.
func (g *grid) colWidth(i, width int) int {
	if g.wide[i] {
		return max(g.widths[i], min(g.full[i], width-g.gutterWidth()-4))
	}
	return g.widths[i]
}

// toggleWide expands the current column to fit its content (or shrinks it back).
func (g *grid) toggleWide() {
	if g.wide == nil {
		g.wide = map[int]bool{}
	}
	g.wide[g.col] = !g.wide[g.col]
}

func (g *grid) scrollCols(width int) {
	if g.col < g.colOff {
		g.colOff = g.col
	}
	for g.colOff < g.col && g.lastFullyVisible(g.colOff, width) < g.col {
		g.colOff++
	}
}

func (g *grid) current() (db.Cell, bool) {
	if g.cursor < len(g.rows) && g.col < len(g.rows[g.cursor]) {
		return g.rows[g.cursor][g.col], true
	}
	return db.Cell{}, false
}

// render draws the grid into exactly width x height cells.
func (g *grid) render(width, height int) string {
	if len(g.cols) == 0 {
		return padBlock("", width, height)
	}
	g.scrollRows(height)
	g.scrollCols(width)

	gw := g.gutterWidth()
	type visCol struct{ idx, w int }
	var vis []visCol
	x := gw
	for j := g.colOff; j < len(g.cols); j++ {
		w := g.colWidth(j, width)
		if x+w+3 > width {
			if rem := width - x - 3; rem >= 3 {
				vis = append(vis, visCol{j, rem})
			}
			break
		}
		vis = append(vis, visCol{j, w})
		x += w + 3
	}

	lines := make([]string, 0, height)
	sep := sRule.Render("│")

	// Header.
	var hb strings.Builder
	hb.WriteString(strings.Repeat(" ", gw))
	for _, vc := range vis {
		name := g.cols[vc.idx]
		mark := ""
		if g.sortCol != "" && g.sortCol == name {
			mark = " ▲"
			if g.sortDesc {
				mark = " ▼"
			}
		}
		label := ansi.Truncate(name, max(1, vc.w-ansi.StringWidth(mark)), "…")
		pad := vc.w - ansi.StringWidth(label) - ansi.StringWidth(mark)
		var cell string
		if g.numeric[vc.idx] {
			cell = strings.Repeat(" ", max(0, pad)) + label
		} else {
			cell = label + strings.Repeat(" ", max(0, pad))
		}
		st := sHeader
		if vc.idx == g.col {
			st = sHeaderCur
		}
		hb.WriteString(sep)
		hb.WriteString(st.Render(" " + cell + sSortMark.Inherit(st).Render(mark) + " "))
	}
	lines = append(lines, hb.String())

	// Rule.
	var rb strings.Builder
	rb.WriteString(strings.Repeat("─", gw))
	for _, vc := range vis {
		rb.WriteString("┼")
		rb.WriteString(strings.Repeat("─", vc.w+2))
	}
	lines = append(lines, sRuleStrong.Render(rb.String()))

	// Body.
	bh := g.bodyHeight(height)
	if len(g.rows) == 0 {
		lines = append(lines, sMuted.Render(strings.Repeat(" ", gw)+"  (no rows)"))
	}
	for i := g.rowOff; i < len(g.rows) && i < g.rowOff+bh; i++ {
		isCur := i == g.cursor
		var b strings.Builder
		num := strconv.Itoa(i + 1)
		numStyle := sRowNum
		if isCur {
			numStyle = sRowNumCur
		}
		b.WriteString(numStyle.Render(strings.Repeat(" ", gw-1-len(num)) + num + " "))
		used := gw
		for _, vc := range vis {
			text := g.disp[i][vc.idx]
			cell := g.rows[i][vc.idx]
			if ansi.StringWidth(text) > vc.w {
				text = ansi.Truncate(text, vc.w, "…")
			}
			pad := strings.Repeat(" ", max(0, vc.w-ansi.StringWidth(text)))
			if g.numeric[vc.idx] && !cell.Null {
				text = pad + text
			} else {
				text = text + pad
			}
			st := sCell
			switch {
			case cell.Null:
				st = sNull
			case g.numeric[vc.idx]:
				st = sNumber
			case g.boolean[vc.idx]:
				st = sBool
			}
			sepSt := sRule
			if isCur {
				bg := cCursorRow
				if vc.idx == g.col {
					bg = cCursorCel
					st = st.Bold(true)
				}
				st = st.Background(bg)
				sepSt = sepSt.Background(cCursorRow)
			}
			b.WriteString(sepSt.Render("│"))
			b.WriteString(st.Render(" "))
			b.WriteString(renderMatches(text, g.highlight, st))
			b.WriteString(st.Render(" "))
			used += vc.w + 3
		}
		if isCur && used < width {
			b.WriteString(lipgloss.NewStyle().Background(cCursorRow).Render(strings.Repeat(" ", width-used)))
		}
		lines = append(lines, b.String())
	}
	return padBlock(strings.Join(lines, "\n"), width, height)
}

// padBlock pads/truncates s to exactly width x height.
func padBlock(s string, width, height int) string {
	if height <= 0 {
		return ""
	}
	width = max(width, 0)
	lines := strings.Split(s, "\n")
	if len(lines) > height {
		lines = lines[:height]
	}
	for i, l := range lines {
		w := ansi.StringWidth(l)
		if w > width {
			lines[i] = ansi.Truncate(l, width, "")
		} else if w < width {
			lines[i] = l + strings.Repeat(" ", width-w)
		}
	}
	for len(lines) < height {
		lines = append(lines, strings.Repeat(" ", width))
	}
	return strings.Join(lines, "\n")
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// renderMatches renders text with st, emphasising case-insensitive
// occurrences of term.
func renderMatches(text, term string, st lipgloss.Style) string {
	if term == "" {
		return st.Render(text)
	}
	lower, lterm := strings.ToLower(text), strings.ToLower(term)
	if len(lower) != len(text) || !strings.Contains(lower, lterm) {
		return st.Render(text)
	}
	hl := st.Foreground(cSurface).Background(cMatch).Bold(true)
	var b strings.Builder
	for {
		i := strings.Index(lower, lterm)
		if i < 0 {
			b.WriteString(st.Render(text))
			break
		}
		if i > 0 {
			b.WriteString(st.Render(text[:i]))
		}
		b.WriteString(hl.Render(text[i : i+len(lterm)]))
		text, lower = text[i+len(lterm):], lower[i+len(lterm):]
		if text == "" {
			break
		}
	}
	return b.String()
}

func (g *grid) cellMatches(r, c int) bool {
	cell := g.rows[r][c]
	return !cell.Null && strings.Contains(strings.ToLower(cell.Val), strings.ToLower(g.highlight))
}

// findMatch moves the cursor to the next (dir=1) or previous (dir=-1) cell
// containing the highlight term, in reading order, wrapping around.
// It reports whether a match was found and whether the search wrapped.
func (g *grid) findMatch(dir int) (found, wrapped bool) {
	if g.highlight == "" || len(g.rows) == 0 || len(g.cols) == 0 {
		return false, false
	}
	n := len(g.rows) * len(g.cols)
	start := g.cursor*len(g.cols) + g.col
	for i := 1; i <= n; i++ {
		idx := ((start+dir*i)%n + n) % n
		r, c := idx/len(g.cols), idx%len(g.cols)
		if g.cellMatches(r, c) {
			wrapped = (dir > 0 && idx <= start) || (dir < 0 && idx >= start)
			g.cursor, g.col = r, c
			return true, wrapped
		}
	}
	return false, false
}

// countMatches counts matching cells among the loaded rows.
func (g *grid) countMatches() int {
	if g.highlight == "" {
		return 0
	}
	n := 0
	for r := range g.rows {
		for c := range g.cols {
			if c < len(g.rows[r]) && g.cellMatches(r, c) {
				n++
			}
		}
	}
	return n
}
