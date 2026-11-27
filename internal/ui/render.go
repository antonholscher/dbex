package ui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/antonholscher/dbex/internal/db"
	"github.com/charmbracelet/x/ansi"
)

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
		var preview func(idx, w, h int) string
		if a.finder.kind == finderJoins {
			preview = a.renderJoinPreview
		}
		if a.finder.kind == finderTables {
			preview = func(idx, w, h int) string {
				if idx >= len(a.tables) {
					return ""
				}
				return a.renderPreview(a.tables[idx], w, h)
			}
		}
		loading := (a.finder.kind == finderTables && a.tables == nil) || (a.finder.kind == finderJoins && !a.fksLoaded)
		fb := a.finder.render(a.width, a.height, loading, preview)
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
				fmt.Sprintf("col %d/%d", g.col+1, len(g.vis)))
			if n := len(g.cols) - len(g.vis); n > 0 {
				parts = append(parts, fmt.Sprintf("%d hidden", n))
			}
			if n := len(g.pins); n > 0 {
				parts = append(parts, fmt.Sprintf("%d pinned", n))
			}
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
	if sc := a.showCmd(); sc != "" {
		right = sMatch.Render(sc) + "  " + right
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
	case a.finder != nil && a.finder.kind == finderJoins:
		s = keyHints("↑↓", "select", "enter", "join", "tab", "inner / left / right / full", "esc", "cancel")
	case a.finder != nil && a.finder.kind == finderColumns:
		s = keyHints("↑↓", "select", "enter", "jump", "tab", "show / hide", "esc", "close")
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

type helpSection struct {
	title string
	keys  [][2]string
}

// helpColumns is the content of the ? overlay, as columns of sections.
func helpColumns() [][]helpSection {
	return [][]helpSection{
		{
			{"Global", [][2]string{
				{"ctrl+p", "fuzzy-find a table"},
				{"ctrl+t / ctrl+w", "new tab / close tab"},
				{"gt / gT", "next / previous tab ({n}gt: tab n)"},
				{"ctrl+1…9", "jump to tab (alt+1…9 also works)"},
				{"ctrl+o / ctrl+i", "jump back / forward (tab = ctrl+i)"},
				{"ctrl+e / :", "SQL editor (joins, anything)"},
				{"esc", "go back one step"},
				{"q", "quit (asks first)"},
			}},
			{"Movement (take a count: 5j, 20G)", [][2]string{
				{"hjkl / arrows", "move"},
				{"ctrl+d / ctrl+u", "half page down / up"},
				{"ctrl+f / ctrl+b", "page down / up"},
				{"gg / G", "first / last row ({n}G: row n)"},
				{"0 / $ / {n}|", "first / last / nth column"},
				{"zz / zt / zb", "scroll row to middle / top / bottom"},
			}},
		},
		{
			{"Table", [][2]string{
				{"/", "quick search in every column"},
				{"*", "search for the value under the cursor"},
				{"n / N", "next / previous match"},
				{"ctrl+g", "filter with a WHERE clause"},
				{"s", "sort by column (asc → desc → off)"},
				{"enter", "show row details"},
				{"y / Y", "copy cell / row as JSON"},
				{"w", "widen / narrow column"},
				{"H / L", "move column left / right (shift+←→)"},
				{"V", "hide column"},
				{"C", "columns: jump to, show / hide"},
				{"J / ctrl+shift+p", "join a table by foreign key"},
				{"space", "pin / unpin row (shift+space)"},
				{"e", "edit query as SQL"},
				{"r", "refresh"},
			}},
		},
	}
}

func renderHelp() string {
	var cols []string
	for ci, col := range helpColumns() {
		var b strings.Builder
		for i, s := range col {
			if i > 0 {
				b.WriteString("\n")
			}
			b.WriteString(sTitle.Render(s.title) + "\n")
			for _, k := range s.keys {
				b.WriteString(sHelpKey.Render(fmt.Sprintf("  %-18s", k[0])) + sHelpDesc.Render(k[1]) + "\n")
			}
		}
		block := strings.TrimRight(b.String(), "\n")
		if ci > 0 {
			block = lipgloss.NewStyle().PaddingLeft(4).Render(block)
		}
		cols = append(cols, block)
	}
	body := lipgloss.JoinHorizontal(lipgloss.Top, cols...)
	return sBox.Padding(1, 2).Render(body + "\n\n" + sMuted.Render("press esc to close"))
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
