package ui

import (
	"fmt"
	"strings"

	"github.com/antonholscher/dbex/internal/db"
	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/sahilm/fuzzy"
)

type finderMatch struct {
	idx     int
	matched []int
}

// finder is the ctrl+p fuzzy table picker.
type finder struct {
	input   textinput.Model
	names   []string
	tables  []db.Table
	matches []finderMatch
	cursor  int
	off     int
	newTab  bool // opened together with a new tab: cancelling closes the tab
}

func newFinder(c *db.Conn, tables []db.Table, newTab bool) *finder {
	ti := textinput.New()
	ti.Prompt = ""
	ti.Placeholder = "search tables…"
	ti.PlaceholderStyle = sMuted
	ti.TextStyle = sText
	ti.Cursor.Style = lipgloss.NewStyle().Foreground(cAccent2)
	ti.Cursor.SetMode(cursor.CursorStatic)
	ti.Focus()
	f := &finder{input: ti, newTab: newTab}
	f.setTables(c, tables)
	return f
}

func (f *finder) setTables(c *db.Conn, tables []db.Table) {
	f.tables = tables
	f.names = make([]string, len(tables))
	for i, t := range tables {
		f.names[i] = c.DisplayName(t)
	}
	f.refilter()
}

func (f *finder) refilter() {
	q := strings.TrimSpace(f.input.Value())
	f.matches = f.matches[:0]
	if q == "" {
		for i := range f.names {
			f.matches = append(f.matches, finderMatch{idx: i})
		}
	} else {
		for _, m := range fuzzy.Find(q, f.names) {
			f.matches = append(f.matches, finderMatch{idx: m.Index, matched: m.MatchedIndexes})
		}
	}
	f.cursor = 0
	f.off = 0
}

func (f *finder) selected() (db.Table, bool) {
	if f.cursor < len(f.matches) {
		return f.tables[f.matches[f.cursor].idx], true
	}
	return db.Table{}, false
}

func (f *finder) move(delta int) {
	if len(f.matches) == 0 {
		return
	}
	f.cursor = clamp(f.cursor+delta, 0, len(f.matches)-1)
}

// update handles a key; it reports whether the key was consumed by the input.
func (f *finder) update(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "up", "ctrl+k", "ctrl+p":
		f.move(-1)
		return nil
	case "down", "ctrl+j", "ctrl+n":
		f.move(1)
		return nil
	case "pgup":
		f.move(-10)
		return nil
	case "pgdown":
		f.move(10)
		return nil
	}
	before := f.input.Value()
	var cmd tea.Cmd
	f.input, cmd = f.input.Update(msg)
	if f.input.Value() != before {
		f.refilter()
	}
	return cmd
}

func (f *finder) boxSize(sw, sh int) (int, int) {
	return max(20, min(110, sw-4)), max(7, min(26, sh-2))
}

// render draws the finder box. cols holds cached column info per table key.
func (f *finder) render(sw, sh int, loading bool, preview func(db.Table, int, int) string) string {
	w, h := f.boxSize(sw, sh)
	innerW := w - 4 // border + padding
	innerH := h - 2

	listW := innerW
	showPreview := innerW >= 70
	if showPreview {
		listW = innerW * 9 / 20
	}

	// Header: prompt + counter.
	counter := sMuted.Render(fmt.Sprintf("%d/%d", len(f.matches), len(f.tables)))
	f.input.Width = max(5, listW-4-ansi.StringWidth(counter))
	prompt := sPromptMark.Render("❯ ") + f.input.View()
	header := prompt + strings.Repeat(" ", max(1, listW-ansi.StringWidth(prompt)-ansi.StringWidth(counter))) + counter
	header = padBlock(header, listW, 1)

	listH := innerH - 2
	if f.cursor < f.off {
		f.off = f.cursor
	}
	if f.cursor >= f.off+listH {
		f.off = f.cursor - listH + 1
	}

	var rows []string
	if loading {
		rows = append(rows, sMuted.Render("  loading tables…"))
	} else if len(f.matches) == 0 {
		rows = append(rows, sMuted.Render("  no matches"))
	}
	for i := f.off; i < len(f.matches) && i < f.off+listH; i++ {
		m := f.matches[i]
		t := f.tables[m.idx]
		name := highlight(f.names[m.idx], m.matched, i == f.cursor)
		typ := ""
		if t.Type != "table" {
			typ = t.Type
		}
		nameW := listW - 3 - len(typ) - 1
		if ansi.StringWidth(name) > nameW {
			name = ansi.Truncate(name, nameW, "…")
		}
		gap := strings.Repeat(" ", max(1, listW-3-ansi.StringWidth(name)-len(typ)))
		var line string
		if i == f.cursor {
			line = sPointer.Render("▌ ") + sSelected.Render(" "+name+sSelected.Render(gap)+sTypeTag.Inherit(sSelected).Render(typ))
		} else {
			line = "   " + name + gap + sTypeTag.Render(typ)
		}
		rows = append(rows, line)
	}
	list := padBlock(header+"\n"+sRule.Render(strings.Repeat("─", listW))+"\n"+strings.Join(rows, "\n"), listW, innerH)

	content := list
	if showPreview {
		pw := innerW - listW - 3
		var pv string
		if t, ok := f.selected(); ok {
			pv = preview(t, pw, innerH)
		}
		divider := sRule.Render(strings.TrimRight(strings.Repeat(" │\n", innerH), "\n"))
		content = lipgloss.JoinHorizontal(lipgloss.Top, list, divider+" ", padBlock(pv, pw, innerH))
	}
	title := sBrand.Render("tables")
	box := sBox.Width(w - 2).Render(content)
	// Put the title into the top border.
	lines := strings.Split(box, "\n")
	if len(lines) > 0 {
		top := lines[0]
		lines[0] = ansi.Truncate(top, 2, "") + title + ansi.TruncateLeft(top, 2+ansi.StringWidth(title), "")
	}
	return strings.Join(lines, "\n")
}

// highlight renders name with the fuzzy-matched characters emphasised.
func highlight(name string, matched []int, selected bool) string {
	base := sText
	if selected {
		base = sTitle.Background(cSurface2)
	}
	if len(matched) == 0 {
		return base.Render(name)
	}
	ms := sMatch
	if selected {
		ms = ms.Background(cSurface2)
	}
	set := make(map[int]bool, len(matched))
	for _, m := range matched {
		set[m] = true
	}
	var b strings.Builder
	for i, r := range name { // MatchedIndexes are byte offsets
		if set[i] {
			b.WriteString(ms.Render(string(r)))
		} else {
			b.WriteString(base.Render(string(r)))
		}
	}
	return b.String()
}
