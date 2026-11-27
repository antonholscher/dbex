package ui

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/sahilm/fuzzy"
)

type finderKind int

const (
	finderTables  finderKind = iota // ctrl+p: open a table
	finderColumns                   // C: jump to / show / hide columns
	finderJoins                     // ctrl+shift+p / J: foreign-key joins
)

// finderItem is one entry in a finder list.
type finderItem struct {
	name string // fuzzy-matched label
	tag  string // muted tag shown on the right
	dim  bool   // render the name muted (e.g. a hidden column)
}

type finderMatch struct {
	idx     int
	matched []int
}

// finder is a fuzzy picker shown as a centred box (fzf-style).
type finder struct {
	kind    finderKind
	title   string
	footer  string // key hints shown under the list
	input   textinput.Model
	items   []finderItem
	names   []string
	matches []finderMatch
	cursor  int
	off     int
	newTab  bool // opened together with a new tab: cancelling closes the tab

	target *tableView // finderColumns: the view whose columns are listed
	colIdx []int      // finderColumns: data column index of each item

	joinSrc   *tableView      // finderJoins: the view being joined from
	joinSpec  *joinSpec       // finderJoins: the join chain so far
	joinCands []joinCandidate // finderJoins: one per item
	joinKind  int             // finderJoins: index into joinKindsFor
}

func newFinder(kind finderKind, title, placeholder string, items []finderItem) *finder {
	f := &finder{kind: kind, title: title, input: newInput(placeholder)}
	f.setItems(items, false)
	return f
}

// setItems replaces the list, keeping the query. With keepCursor the
// selection stays on the same position (used when items change in place).
func (f *finder) setItems(items []finderItem, keepCursor bool) {
	cur, off := f.cursor, f.off
	f.items = items
	f.names = make([]string, len(items))
	for i, it := range items {
		f.names[i] = it.name
	}
	f.refilter()
	if keepCursor && len(f.matches) > 0 {
		f.cursor, f.off = clamp(cur, 0, len(f.matches)-1), off
	}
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

// selected returns the index (into items) of the highlighted entry.
func (f *finder) selected() (int, bool) {
	if f.cursor < len(f.matches) {
		return f.matches[f.cursor].idx, true
	}
	return 0, false
}

func (f *finder) move(delta int) {
	if len(f.matches) == 0 {
		return
	}
	f.cursor = clamp(f.cursor+delta, 0, len(f.matches)-1)
}

// update handles navigation keys and passes the rest to the input.
func (f *finder) update(msg tea.Msg) tea.Cmd {
	if k, ok := msg.(tea.KeyPressMsg); ok {
		switch k.String() {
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

// render draws the finder box. preview, if not nil, renders the right-hand
// pane for the selected item.
func (f *finder) render(sw, sh int, loading bool, preview func(idx, w, h int) string) string {
	w, h := f.boxSize(sw, sh)
	innerW := w - 4 // border + padding
	innerH := h - 2

	listW := innerW
	showPreview := preview != nil && innerW >= 70
	if showPreview {
		listW = innerW * 9 / 20
	}

	// Header: prompt + counter.
	counter := sMuted.Render(fmt.Sprintf("%d/%d", len(f.matches), len(f.items)))
	f.input.SetWidth(max(5, listW-4-ansi.StringWidth(counter)))
	prompt := sPromptMark.Render("❯ ") + f.input.View()
	header := prompt + strings.Repeat(" ", max(1, listW-ansi.StringWidth(prompt)-ansi.StringWidth(counter))) + counter
	header = padBlock(header, listW, 1)

	listH := innerH - 2
	if f.footer != "" {
		listH -= 2
	}
	listH = max(1, listH)
	if f.cursor < f.off {
		f.off = f.cursor
	}
	if f.cursor >= f.off+listH {
		f.off = f.cursor - listH + 1
	}

	var rows []string
	if loading {
		rows = append(rows, sMuted.Render("  loading…"))
	} else if len(f.matches) == 0 {
		rows = append(rows, sMuted.Render("  no matches"))
	}
	for i := f.off; i < len(f.matches) && i < f.off+listH; i++ {
		m := f.matches[i]
		it := f.items[m.idx]
		name := highlight(f.names[m.idx], m.matched, i == f.cursor, it.dim)
		tag := it.tag
		// Keep the name readable: long tags are truncated first.
		avail := listW - 3
		if nameW := ansi.StringWidth(f.names[m.idx]); nameW+2+ansi.StringWidth(tag) > avail {
			tag = ansi.Truncate(tag, max(0, avail-min(nameW, avail*6/10)-2), "…")
		}
		tagW := ansi.StringWidth(tag)
		nameW := listW - 3 - tagW - 1
		if ansi.StringWidth(name) > nameW {
			name = ansi.Truncate(name, max(1, nameW), "…")
		}
		gap := strings.Repeat(" ", max(1, listW-3-ansi.StringWidth(name)-tagW))
		var line string
		if i == f.cursor {
			line = sPointer.Render("▌ ") + sSelected.Render(" "+name+sSelected.Render(gap)+sTypeTag.Inherit(sSelected).Render(tag))
		} else {
			line = "   " + name + gap + sTypeTag.Render(tag)
		}
		rows = append(rows, line)
	}
	body := header + "\n" + sRule.Render(strings.Repeat("─", listW)) + "\n" + padBlock(strings.Join(rows, "\n"), listW, listH)
	if f.footer != "" {
		body += "\n" + sRule.Render(strings.Repeat("─", listW)) + "\n" + padBlock(ansi.Truncate(f.footer, listW, "…"), listW, 1)
	}
	list := padBlock(body, listW, innerH)

	content := list
	if showPreview {
		pw := innerW - listW - 3
		var pv string
		if idx, ok := f.selected(); ok {
			pv = preview(idx, pw, innerH)
		}
		divider := sRule.Render(strings.TrimRight(strings.Repeat(" │\n", innerH), "\n"))
		content = lipgloss.JoinHorizontal(lipgloss.Top, list, divider+" ", padBlock(pv, pw, innerH))
	}
	title := sBrand.Render(f.title)
	box := sBox.Width(w).Render(content) // Width includes border and padding
	// Put the title into the top border.
	lines := strings.Split(box, "\n")
	if len(lines) > 0 {
		top := lines[0]
		lines[0] = ansi.Truncate(top, 2, "") + title + ansi.TruncateLeft(top, 2+ansi.StringWidth(title), "")
	}
	return strings.Join(lines, "\n")
}

// highlight renders name with the fuzzy-matched characters emphasised.
func highlight(name string, matched []int, selected, dim bool) string {
	base := sText
	if dim {
		base = sMuted
	}
	if selected {
		base = base.Bold(true).Background(cSurface2)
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
