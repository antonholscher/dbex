package ui

import (
	"strings"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type promptKind int

const (
	promptWhere promptKind = iota
	promptSQL
)

// prompt is the single-line input shown at the bottom of the screen for
// "/" (WHERE clause on the open table) and ":" (free SQL).
type prompt struct {
	kind   promptKind
	prefix string // e.g. `SELECT * FROM "users" WHERE`
	input  textinput.Model
	target *tableView // the view a WHERE prompt filters
	err    error

	history []string
	histPos int // len(history) means "not browsing"
	draft   string
}

func newPrompt(kind promptKind, prefix, value string, target *tableView, history []string) *prompt {
	ti := textinput.New()
	ti.Prompt = ""
	ti.TextStyle = sText
	ti.Cursor.Style = lipgloss.NewStyle().Foreground(cAccent2)
	ti.SetValue(value)
	ti.CursorEnd()
	ti.Cursor.SetMode(cursor.CursorStatic)
	ti.Focus()
	if kind == promptWhere {
		ti.Placeholder = "e.g. age > 30 AND name LIKE 'A%'"
	} else {
		ti.Placeholder = "SELECT …"
	}
	ti.PlaceholderStyle = sMuted
	return &prompt{kind: kind, prefix: prefix, input: ti, target: target, history: history, histPos: len(history)}
}

func (p *prompt) update(msg tea.KeyMsg) tea.Cmd {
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
	mark := sPromptMark.Render("/ ")
	if p.kind == promptSQL {
		mark = sPromptMark.Render(": ")
	}
	pre := ""
	if p.prefix != "" {
		pre = highlightSQL(p.prefix) + " "
	}
	avail := width - ansi.StringWidth(mark) - ansi.StringWidth(pre) - 1
	if avail < 20 {
		// Not enough room for the prefix: drop it.
		pre = ""
		avail = width - ansi.StringWidth(mark) - 1
	}
	p.input.Width = max(1, avail)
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
}

// highlightSQL lightly colours SQL keywords for status lines.
func highlightSQL(s string) string {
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
