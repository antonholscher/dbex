package ui

import (
	"regexp"
	"sort"
	"strings"
	"unicode"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/antonholscher/dbex/internal/db"
	"github.com/charmbracelet/x/ansi"
)

// editor is the multi-line SQL editor (ctrl+e / :). Whatever it runs opens
// as a result view in the current tab.
type editor struct {
	ta      textarea.Model
	err     error
	cands   []string // completion candidates from the last tab press
	candIdx int      // candidate inserted by repeated tab presses (-1: none)

	hist    []string
	histPos int
	draft   string
}

func newEditor(value string, hist []string) *editor {
	ta := textarea.New()
	ta.Prompt = " "
	ta.ShowLineNumbers = true
	ta.Placeholder = "SELECT … FROM … JOIN … — any SQL statement"
	ta.CharLimit = 0
	ta.MaxHeight = 0
	st := textarea.DefaultDarkStyles()
	st.Focused.Base = lipgloss.NewStyle()
	st.Focused.Text = sText
	st.Focused.Placeholder = sMuted
	st.Focused.LineNumber = sMuted
	st.Focused.CursorLineNumber = sHeader
	st.Focused.CursorLine = sText.Background(cCursorRow)
	st.Focused.EndOfBuffer = sMuted
	st.Focused.Prompt = sMuted
	st.Cursor.Color = cAccent2
	st.Cursor.Blink = false
	ta.SetStyles(st)
	ta.SetWidth(80)
	ta.SetHeight(10)
	ta.SetValue(value)
	ta.Focus()
	return &editor{ta: ta, hist: hist, histPos: len(hist)}
}

func (e *editor) value() string { return e.ta.Value() }

// statement returns the SQL to run: trimmed, without a trailing semicolon.
func (e *editor) statement() string {
	return strings.TrimRight(strings.TrimSpace(e.ta.Value()), "; \t\r\n")
}

func (e *editor) history(delta int) {
	if len(e.hist) == 0 {
		return
	}
	pos := clamp(e.histPos+delta, 0, len(e.hist))
	// Skip entries identical to what is already in the editor.
	for pos < len(e.hist) && pos != e.histPos && e.hist[pos] == strings.TrimSpace(e.ta.Value()) {
		next := clamp(pos+delta, 0, len(e.hist))
		if next == pos {
			break
		}
		pos = next
	}
	if pos == e.histPos {
		return
	}
	if e.histPos == len(e.hist) {
		e.draft = e.ta.Value()
	}
	e.histPos = pos
	if pos == len(e.hist) {
		e.ta.SetValue(e.draft)
	} else {
		e.ta.SetValue(e.hist[pos])
	}
}

func (e *editor) update(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	e.ta, cmd = e.ta.Update(msg)
	e.err = nil
	return cmd
}

// render draws the editor as a centred box for a screen of sw x sh.
func (e *editor) render(sw, sh int) string {
	w := max(30, min(120, sw-4))
	h := max(8, min(min(24, sh-2), e.ta.LineCount()+9))
	innerW := w - 4
	innerH := h - 2
	taH := max(1, innerH-3)
	e.ta.SetWidth(innerW)
	e.ta.SetHeight(taH)

	var info string
	switch {
	case e.err != nil:
		info = sError.Render(ansi.Truncate("✗ "+strings.ReplaceAll(e.err.Error(), "\n", " "), innerW, "…"))
	case len(e.cands) > 0:
		parts := make([]string, len(e.cands))
		for i, c := range e.cands {
			if i == e.candIdx {
				parts[i] = sMatch.Render(c)
			} else {
				parts[i] = sMuted.Render(c)
			}
		}
		info = ansi.Truncate(strings.Join(parts, "  "), innerW, "…")
	}
	hints := keyHints("ctrl+r", "run", "tab", "complete", "ctrl+↑↓", "history", "ctrl+l", "clear", "esc", "close")
	sep := sRule.Render(strings.Repeat("─", innerW))
	content := padBlock(e.ta.View(), innerW, taH) + "\n" + sep + "\n" +
		padBlock(info, innerW, 1) + "\n" + padBlock(ansi.Truncate(hints, innerW, ""), innerW, 1)
	box := sBox.Width(w).Render(content)
	lines := strings.Split(box, "\n")
	title := sBrand.Render("sql")
	lines[0] = ansi.Truncate(lines[0], 2, "") + title + ansi.TruncateLeft(lines[0], 2+ansi.StringWidth(title), "")
	return strings.Join(lines, "\n")
}

// ---------------------------------------------------------------------------
// completion

var sqlCompletionKeywords = []string{
	"SELECT", "FROM", "WHERE", "JOIN", "INNER JOIN", "LEFT JOIN", "RIGHT JOIN", "FULL OUTER JOIN",
	"CROSS JOIN", "ON", "USING", "GROUP BY", "ORDER BY", "HAVING", "LIMIT", "OFFSET", "AS", "AND",
	"OR", "NOT", "IN", "IS NULL", "IS NOT NULL", "LIKE", "ILIKE", "BETWEEN", "DISTINCT", "COUNT",
	"SUM", "AVG", "MIN", "MAX", "CASE", "WHEN", "THEN", "ELSE", "END", "WITH", "UNION", "UNION ALL",
	"EXISTS", "DESC", "ASC", "COALESCE", "CAST", "INSERT INTO", "VALUES", "UPDATE", "SET", "DELETE FROM",
	"RETURNING", "EXPLAIN",
}

var asAliasRe = regexp.MustCompile(`(?i)\bas\s+([A-Za-z_][A-Za-z0-9_]*)`)

var fromJoinRe = regexp.MustCompile(`(?i)\b(?:from|join|update|into)\s+([A-Za-z0-9_."]+)(?:\s+(?:as\s+)?([A-Za-z_][A-Za-z0-9_]*))?`)

// referencedTables maps lower-cased names and aliases used in query to the
// table name they refer to.
func referencedTables(query string) map[string]string {
	out := map[string]string{}
	for _, m := range fromJoinRe.FindAllStringSubmatch(query, -1) {
		name := strings.ReplaceAll(m[1], `"`, "")
		out[strings.ToLower(name)] = name
		if i := strings.LastIndexByte(name, '.'); i >= 0 {
			out[strings.ToLower(name[i+1:])] = name
		}
		if alias := m[2]; alias != "" && !isKeyword(alias) {
			out[strings.ToLower(alias)] = name
		}
	}
	return out
}

func isKeyword(s string) bool {
	switch strings.ToUpper(s) {
	case "WHERE", "ON", "JOIN", "INNER", "LEFT", "RIGHT", "FULL", "CROSS", "OUTER", "GROUP", "ORDER",
		"LIMIT", "OFFSET", "USING", "HAVING", "UNION", "SET", "VALUES", "NATURAL", "WINDOW", "RETURNING":
		return true
	}
	return false
}

// completionPrefix returns the identifier-ish text before the cursor.
func completionPrefix(e *editor) string {
	lines := strings.Split(e.ta.Value(), "\n")
	row := e.ta.Line()
	if row >= len(lines) {
		return ""
	}
	rs := []rune(lines[row])
	col := min(e.ta.Column(), len(rs))
	i := col
	for i > 0 && (unicode.IsLetter(rs[i-1]) || unicode.IsDigit(rs[i-1]) || rs[i-1] == '_' || rs[i-1] == '.') {
		i--
	}
	return string(rs[i:col])
}

func (a *App) findTable(name string) (db.Table, bool) {
	ln := strings.ToLower(name)
	for _, t := range a.tables {
		if strings.ToLower(a.conn.DisplayName(t)) == ln || strings.ToLower(t.Schema+"."+t.Name) == ln {
			return t, true
		}
	}
	for _, t := range a.tables {
		if strings.ToLower(t.Name) == ln {
			return t, true
		}
	}
	return db.Table{}, false
}

func (a *App) columnsOf(t db.Table) []db.Column {
	if e := a.colCache[t.Key()]; e != nil {
		return e.cols
	}
	return nil
}

// completionCandidates returns completions for word (which may be
// qualified, as in "u.em").
func (a *App) completionCandidates(query, word string) []string {
	refs := referencedTables(query)
	qual, part := "", word
	if i := strings.LastIndexByte(word, '.'); i >= 0 {
		qual, part = word[:i], word[i+1:]
	}

	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		if seen[s] || !strings.HasPrefix(strings.ToLower(s), strings.ToLower(part)) || strings.EqualFold(s, part) {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	addCols := func(t db.Table) {
		for _, c := range a.columnsOf(t) {
			add(c.Name)
		}
	}

	if qual != "" {
		name := qual
		if n, ok := refs[strings.ToLower(qual)]; ok {
			name = n
		}
		if t, ok := a.findTable(name); ok {
			addCols(t)
			return out
		}
		// A schema: complete table names in it.
		for _, t := range a.tables {
			if strings.EqualFold(t.Schema, qual) {
				add(t.Name)
			}
		}
		return out
	}

	if part == "" {
		return nil
	}
	// Output aliases defined in this query ("… AS revenue") come first.
	for _, m := range asAliasRe.FindAllStringSubmatch(query, -1) {
		if !isKeyword(m[1]) {
			add(m[1])
		}
	}
	var cols []string
	for _, name := range refs {
		if t, ok := a.findTable(name); ok {
			for _, c := range a.columnsOf(t) {
				cols = append(cols, c.Name)
			}
		}
	}
	sort.Strings(cols)
	for _, c := range cols {
		add(c)
	}
	for _, t := range a.tables {
		add(a.conn.DisplayName(t))
	}
	for _, k := range sqlCompletionKeywords {
		if part != "" && unicode.IsLower([]rune(part)[0]) {
			k = strings.ToLower(k)
		}
		add(k)
	}
	return out
}

// complete performs tab completion at the editor cursor. With several
// candidates the first press extends to their common prefix and lists them;
// further presses cycle through them.
func (a *App) complete(e *editor) {
	word := completionPrefix(e)
	part := word
	if i := strings.LastIndexByte(word, '.'); i >= 0 {
		part = word[i+1:]
	}
	if len(e.cands) > 1 {
		e.candIdx = (e.candIdx + 1) % len(e.cands)
		e.replaceWord(part, e.cands[e.candIdx])
		return
	}
	cands := a.completionCandidates(e.ta.Value(), word)
	e.cands, e.candIdx = nil, -1
	switch len(cands) {
	case 0:
		return
	case 1:
		e.replaceWord(part, cands[0])
		return
	}
	e.cands = cands
	if lcp := commonPrefixFold(cands); len([]rune(lcp)) > len([]rune(part)) {
		e.replaceWord(part, lcp)
	}
}

// replaceWord replaces old (which ends at the cursor) with repl.
func (e *editor) replaceWord(old, repl string) {
	for range []rune(old) {
		e.ta, _ = e.ta.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	}
	e.ta.InsertString(repl)
}

// commonPrefixFold returns the longest case-insensitive common prefix,
// using the casing of the first string.
func commonPrefixFold(ss []string) string {
	p := []rune(ss[0])
	for _, s := range ss[1:] {
		r := []rune(s)
		n := 0
		for n < len(p) && n < len(r) && unicode.ToLower(p[n]) == unicode.ToLower(r[n]) {
			n++
		}
		p = p[:n]
	}
	return string(p)
}
