package ui

import (
	"fmt"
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

	// Column layout. order lists data column indices in display order
	// (including hidden ones); vis is order without the hidden columns.
	// col and colOff are positions in vis, not data indices.
	order  []int
	hidden map[int]bool
	vis    []int
	layout *colLayout // layout to apply when columns arrive (from a parent view)

	// Pinned rows: copies of rows kept visible at the top of the grid.
	pins    [][]db.Cell
	pinDisp [][]string
	pinned  map[string]bool // rowKey of pinned rows

	cursor, rowOff int // selected row and first visible row
	col, colOff    int // selected column and first visible column (positions in vis)

	sortCol   string
	sortDesc  bool
	highlight string // quick-search term to highlight (case-insensitive)
	total     int64  // total row count if known (for the gutter width), else 0
}

// colLayout is a column order and visibility, by column name, so it can be
// carried over to another view of the same columns.
type colLayout struct {
	order  []string
	hidden map[string]bool
}

func (g *grid) exportLayout() *colLayout {
	l := &colLayout{hidden: map[string]bool{}}
	for _, i := range g.order {
		l.order = append(l.order, g.cols[i])
		if g.hidden[i] {
			l.hidden[g.cols[i]] = true
		}
	}
	return l
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (g *grid) setColumns(cols, types []string) {
	keepLayout := sameStrings(cols, g.cols) && len(g.order) == len(cols)
	if !keepLayout {
		g.order = make([]int, len(cols))
		for i := range cols {
			g.order[i] = i
		}
		g.hidden = map[int]bool{}
		g.wide = nil
		if g.cols != nil {
			g.clearPins() // the columns changed under the pins
		}
	}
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
	// Pins inherited from a parent view must match these columns.
	for i := 0; i < len(g.pins); i++ {
		if len(g.pins[i]) != len(cols) {
			g.clearPins()
			break
		}
	}
	if l := g.layout; l != nil && !keepLayout {
		g.applyLayout(l)
	}
	g.layout = nil
	g.refreshVis()
}

// applyLayout orders and hides columns by name; unknown names are ignored
// and columns not mentioned keep their natural order at the end.
func (g *grid) applyLayout(l *colLayout) {
	idx := map[string]int{}
	for i, c := range g.cols {
		if _, dup := idx[c]; !dup {
			idx[c] = i
		}
	}
	used := map[int]bool{}
	var order []int
	for _, name := range l.order {
		if i, ok := idx[name]; ok && !used[i] {
			order = append(order, i)
			used[i] = true
		}
	}
	for i := range g.cols {
		if !used[i] {
			order = append(order, i)
		}
	}
	g.order = order
	g.hidden = map[int]bool{}
	for name := range l.hidden {
		if i, ok := idx[name]; ok {
			g.hidden[i] = true
		}
	}
}

// refreshVis recomputes the visible columns and keeps the cursor in range.
func (g *grid) refreshVis() {
	g.vis = g.vis[:0]
	for _, i := range g.order {
		if !g.hidden[i] {
			g.vis = append(g.vis, i)
		}
	}
	if g.col >= len(g.vis) {
		g.col = max(0, len(g.vis)-1)
	}
	if g.colOff > g.col {
		g.colOff = g.col
	}
}

// dc is the data column index under the cursor.
func (g *grid) dc() int {
	if g.col < len(g.vis) {
		return g.vis[g.col]
	}
	return 0
}

// visPos returns the display position of data column i, or -1 if hidden.
func (g *grid) visPos(i int) int {
	for p, d := range g.vis {
		if d == i {
			return p
		}
	}
	return -1
}

// moveColumn moves the current column one place left (-1) or right (+1).
func (g *grid) moveColumn(dir, width int) bool {
	to := g.col + dir
	if to < 0 || to >= len(g.vis) {
		return false
	}
	a, b := g.vis[g.col], g.vis[to]
	var pa, pb int
	for p, i := range g.order {
		switch i {
		case a:
			pa = p
		case b:
			pb = p
		}
	}
	g.order[pa], g.order[pb] = g.order[pb], g.order[pa]
	g.refreshVis()
	g.col = to
	g.scrollCols(width)
	return true
}

// hideColumn hides the current column. The last visible column cannot be
// hidden.
func (g *grid) hideColumn() bool {
	if len(g.vis) <= 1 {
		return false
	}
	g.hidden[g.dc()] = true
	g.refreshVis()
	return true
}

// setHidden shows or hides data column i.
func (g *grid) setHidden(i int, hide bool) bool {
	if hide && (g.hidden[i] || len(g.vis) <= 1) {
		return false
	}
	if hide {
		g.hidden[i] = true
	} else {
		delete(g.hidden, i)
	}
	g.refreshVis()
	return true
}

// ---------------------------------------------------------------------------
// pinned rows

func rowKey(r []db.Cell) string {
	var b strings.Builder
	for _, c := range r {
		if c.Null {
			b.WriteString("\x00N")
		} else {
			b.WriteString(c.Val)
		}
		b.WriteByte('\x1f')
	}
	return b.String()
}

func (g *grid) clearPins() {
	g.pins, g.pinDisp, g.pinned = nil, nil, nil
}

// togglePin pins the cursor row, or unpins it if it is pinned.
func (g *grid) togglePin() (pinned bool) {
	if g.cursor >= len(g.rows) {
		return false
	}
	row := g.rows[g.cursor]
	key := rowKey(row)
	if g.pinned[key] {
		delete(g.pinned, key)
		for i, p := range g.pins {
			if rowKey(p) == key {
				g.pins = append(g.pins[:i:i], g.pins[i+1:]...)
				g.pinDisp = append(g.pinDisp[:i:i], g.pinDisp[i+1:]...)
				break
			}
		}
		return false
	}
	if g.pinned == nil {
		g.pinned = map[string]bool{}
	}
	g.pinned[key] = true
	g.pins = append(g.pins, row)
	g.pinDisp = append(g.pinDisp, g.disp[g.cursor])
	return true
}

// copyPins gives g the pinned rows of src (used for derived views of the
// same columns).
func (g *grid) copyPins(src *grid) {
	if len(src.pins) == 0 {
		return
	}
	g.pins = append([][]db.Cell(nil), src.pins...)
	g.pinDisp = append([][]string(nil), src.pinDisp...)
	g.pinned = map[string]bool{}
	for k := range src.pinned {
		g.pinned[k] = true
	}
}

// shownPins is how many pinned rows fit on a screen of the given height.
func (g *grid) shownPins(height int) int {
	return min(len(g.pins), max(1, (height-2)/2))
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

func (g *grid) bodyHeight(height int) int {
	h := height - 2
	if len(g.pins) > 0 {
		h -= g.shownPins(height) + 1
	}
	return max(1, h)
}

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
	if len(g.vis) == 0 {
		return
	}
	g.col = clamp(g.col+delta, 0, len(g.vis)-1)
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
	for j := from; j < len(g.vis); j++ {
		need := g.colWidth(g.vis[j], width) + 3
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
	g.wide[g.dc()] = !g.wide[g.dc()]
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
	if g.cursor < len(g.rows) && g.col < len(g.vis) && g.dc() < len(g.rows[g.cursor]) {
		return g.rows[g.cursor][g.dc()], true
	}
	return db.Cell{}, false
}

// render draws the grid into exactly width x height cells.
func (g *grid) render(width, height int) string {
	if len(g.cols) == 0 || len(g.vis) == 0 {
		return padBlock("", width, height)
	}
	g.scrollRows(height)
	g.scrollCols(width)

	gw := g.gutterWidth()
	var vis []visCol
	x := gw
	for j := g.colOff; j < len(g.vis); j++ {
		w := g.colWidth(g.vis[j], width)
		if x+w+3 > width {
			if rem := width - x - 3; rem >= 3 {
				vis = append(vis, visCol{g.vis[j], j, rem})
			}
			break
		}
		vis = append(vis, visCol{g.vis[j], j, w})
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
		if vc.pos == g.col {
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

	// Pinned rows, then a divider.
	if len(g.pins) > 0 {
		n := g.shownPins(height)
		for i := 0; i < n; i++ {
			lines = append(lines, g.renderRow(g.pins[i], g.pinDisp[i], "●", false, true, vis, width))
		}
		var db strings.Builder
		db.WriteString(strings.Repeat("┄", gw))
		for _, vc := range vis {
			db.WriteString("┄")
			db.WriteString(strings.Repeat("┄", vc.w+2))
		}
		label := ""
		if n < len(g.pins) {
			label = fmt.Sprintf(" +%d pinned ", len(g.pins)-n)
		}
		lines = append(lines, sPinRule.Render(label+ansi.TruncateLeft(db.String(), ansi.StringWidth(label), "")))
	}

	// Body.
	bh := g.bodyHeight(height)
	if len(g.rows) == 0 {
		lines = append(lines, sMuted.Render(strings.Repeat(" ", gw)+"  (no rows)"))
	}
	for i := g.rowOff; i < len(g.rows) && i < g.rowOff+bh; i++ {
		pinned := len(g.pinned) > 0 && g.pinned[rowKey(g.rows[i])]
		lines = append(lines, g.renderRow(g.rows[i], g.disp[i], strconv.Itoa(i+1), i == g.cursor, pinned, vis, width))
	}
	return padBlock(strings.Join(lines, "\n"), width, height)
}

type visCol struct{ idx, pos, w int } // data index, display position, width

// renderRow draws one row. num is the gutter label.
func (g *grid) renderRow(row []db.Cell, disp []string, num string, isCur, pinned bool, vis []visCol, width int) string {
	gw := g.gutterWidth()
	var b strings.Builder
	numStyle := sRowNum
	switch {
	case isCur:
		numStyle = sRowNumCur
	case pinned:
		numStyle = sPinMark
	}
	if pinned && num != "●" {
		num = "●" + num
	}
	b.WriteString(numStyle.Render(strings.Repeat(" ", max(0, gw-1-ansi.StringWidth(num))) + num + " "))
	used := gw
	rowBg := lipgloss.NewStyle()
	hasBg := false
	switch {
	case isCur:
		rowBg, hasBg = rowBg.Background(cCursorRow), true
	case pinned:
		rowBg, hasBg = rowBg.Background(cPinRow), true
	}
	for _, vc := range vis {
		if vc.idx >= len(row) {
			continue
		}
		text := disp[vc.idx]
		cell := row[vc.idx]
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
		if hasBg {
			bg := rowBg.GetBackground()
			if isCur && vc.pos == g.col {
				bg = cCursorCel
				st = st.Bold(true)
			}
			st = st.Background(bg)
			sepSt = sepSt.Background(rowBg.GetBackground())
		}
		b.WriteString(sepSt.Render("│"))
		b.WriteString(st.Render(" "))
		b.WriteString(renderMatches(text, g.highlight, st))
		b.WriteString(st.Render(" "))
		used += vc.w + 3
	}
	if hasBg && used < width {
		b.WriteString(rowBg.Render(strings.Repeat(" ", width-used)))
	}
	return b.String()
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
	if g.highlight == "" || len(g.rows) == 0 || len(g.vis) == 0 {
		return false, false
	}
	nc := len(g.vis)
	n := len(g.rows) * nc
	start := g.cursor*nc + g.col
	for i := 1; i <= n; i++ {
		idx := ((start+dir*i)%n + n) % n
		r, c := idx/nc, idx%nc
		if g.vis[c] < len(g.rows[r]) && g.cellMatches(r, g.vis[c]) {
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
