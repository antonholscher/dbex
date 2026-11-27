package ui

import (
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

type promptKind int

const (
	promptWhere  promptKind = iota // ctrl+g: WHERE clause
	promptSearch                   // /: quick search across all columns
)

// prompt is the single-line input shown at the bottom of the screen for
// ctrl+g (WHERE clause on the open view) and / (quick search).
type prompt struct {
	kind   promptKind
	prefix string // e.g. `SELECT * FROM "users" WHERE`
	input  textinput.Model
	target *tableView // the view being filtered / searched
	err    error

	prevHighlight string // grid highlight to restore if a search is cancelled

	history []string
	histPos int // len(history) means "not browsing"
	draft   string
}

func newPrompt(kind promptKind, prefix, value string, target *tableView, history []string) *prompt {
	placeholder := "e.g. age > 30 AND name LIKE 'A%'"
	if kind == promptSearch {
		placeholder = "type to search every column…"
	}
	ti := newInput(placeholder)
	ti.SetValue(value)
	ti.CursorEnd()
	return &prompt{kind: kind, prefix: prefix, input: ti, target: target, history: history, histPos: len(history)}
}

func (p *prompt) update(msg tea.KeyPressMsg) tea.Cmd {
	switch msg.String() {
	case "up":
		if p.histPos > 0 {
			if p.histPos == len(p.history) {
				p.draft = p.input.Value()
			}
			p.histPos--
			p.input.SetValue(p.history[p.histPos])
			p.input.CursorEnd()
		}
		return nil
	case "down":
		if p.histPos < len(p.history) {
			p.histPos++
			if p.histPos == len(p.history) {
				p.input.SetValue(p.draft)
			} else {
				p.input.SetValue(p.history[p.histPos])
			}
			p.input.CursorEnd()
		}
		return nil
	}
	var cmd tea.Cmd
	p.input, cmd = p.input.Update(msg)
	p.err = nil
	return cmd
}

func (p *prompt) value() string { return strings.TrimSpace(p.input.Value()) }

// render returns one or two lines: the input line and, if present, an error.
func (p *prompt) render(width int) string {
	mark := sPromptMark.Render("› ")
	pre := ""
	if p.prefix != "" {
		pre = highlightSQL(p.prefix) + " "
	}
	if p.kind == promptSearch {
		mark = sPromptMark.Render("/ ")
		pre = sMuted.Render(p.prefix) + " "
	}
	avail := width - ansi.StringWidth(mark) - ansi.StringWidth(pre) - 1
	if avail < 20 {
		// Not enough room for the prefix: drop it.
		pre = ""
		avail = width - ansi.StringWidth(mark) - 1
	}
	p.input.SetWidth(max(1, avail))
	line := mark + pre + p.input.View()
	if p.err != nil {
		e := sError.Render("✗ " + strings.ReplaceAll(p.err.Error(), "\n", " "))
		return padBlock(ansi.Truncate(e, width, "…"), width, 1) + "\n" + padBlock(line, width, 1)
	}
	return padBlock(line, width, 1)
}

var sqlKeywords = map[string]bool{
	"SELECT": true, "FROM": true, "WHERE": true, "ORDER": true, "BY": true, "DESC": true,
	"LIMIT": true, "OFFSET": true, "AND": true, "OR": true, "NOT": true, "COUNT": true,
	"JOIN": true, "INNER": true, "LEFT": true, "RIGHT": true, "FULL": true, "OUTER": true, "ON": true,
}

// highlightSQL lightly colours SQL keywords for status lines.
func highlightSQL(s string) string {
	if strings.Contains(s, "\n") {
		lines := strings.Split(s, "\n")
		for i, l := range lines {
			lines[i] = highlightSQL(l)
		}
		return strings.Join(lines, "\n")
	}
	var b strings.Builder
	for i, w := range strings.Split(s, " ") {
		if i > 0 {
			b.WriteString(" ")
		}
		if sqlKeywords[w] {
			b.WriteString(sKeyword.Render(w))
		} else {
			b.WriteString(sStatusSQL.Render(w))
		}
	}
	return b.String()
}

// newInput returns a focused single-line text input in dbex's style.
func newInput(placeholder string) textinput.Model {
	ti := textinput.New()
	ti.Prompt = ""
	ti.Placeholder = placeholder
	st := textinput.DefaultDarkStyles()
	st.Focused.Text = sText
	st.Focused.Placeholder = sMuted
	st.Focused.Prompt = sText
	st.Cursor.Color = cAccent2
	st.Cursor.Blink = false
	ti.SetStyles(st)
	ti.Focus()
	return ti
}
