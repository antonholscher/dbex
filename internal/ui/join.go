package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/antonholscher/dbex/internal/db"
	"github.com/charmbracelet/x/ansi"
)

// Foreign-key joins (ctrl+shift+p / J): pick a table the current one
// references (or is referenced by) and join it on the key columns.

var joinKinds = []string{"INNER", "LEFT", "RIGHT", "FULL OUTER"}

// joinKindsFor returns the join types the dialect supports.
func joinKindsFor(c *db.Conn) []string {
	if c.Kind == db.MySQL {
		return joinKinds[:3] // no FULL OUTER JOIN in MySQL
	}
	return joinKinds
}

// joinRel is a relation in a join, with its (unique) alias.
type joinRel struct {
	table db.Table
	alias string
}

type joinStep struct {
	kind      string // INNER, LEFT, RIGHT, FULL OUTER
	rel       joinRel
	leftAlias string   // relation the new one is joined to
	leftCols  []string // ... on leftAlias.leftCols[i] = rel.alias.rightCols[i]
	rightCols []string
	fk        string // foreign key used (so it isn't offered again)
}

// joinSpec is a chain of foreign-key joins starting from a table.
type joinSpec struct {
	base      joinRel
	baseWhere string // filter applied to the base table before joining
	baseLabel string // human-readable form of baseWhere, for the status bar
	steps     []joinStep
}

func (s *joinSpec) rels() []joinRel {
	out := []joinRel{s.base}
	for _, st := range s.steps {
		out = append(out, st.rel)
	}
	return out
}

// with returns a copy of s with another step appended.
func (s *joinSpec) with(st joinStep) *joinSpec {
	n := *s
	n.steps = append(append([]joinStep(nil), s.steps...), st)
	return &n
}

func (s *joinSpec) usesFK(key string) bool {
	for _, st := range s.steps {
		if st.fk == key {
			return true
		}
	}
	return false
}

// aliasFor picks an unused alias for t: its name, or name_2, name_3, …
func (s *joinSpec) aliasFor(t db.Table) string {
	taken := map[string]bool{}
	for _, r := range s.rels() {
		taken[strings.ToLower(r.alias)] = true
	}
	alias := t.Name
	for n := 2; taken[strings.ToLower(alias)]; n++ {
		alias = fmt.Sprintf("%s_%d", t.Name, n)
	}
	return alias
}

func (s *joinSpec) title() string {
	parts := []string{s.base.alias}
	for _, st := range s.steps {
		parts = append(parts, st.rel.alias)
	}
	return strings.Join(parts, "+")
}

// sql builds the join. The base table's columns keep their names; columns
// of joined tables are named "alias.column" so every output column is
// unique (and the result can be searched, filtered and sorted).
func (s *joinSpec) sql(c *db.Conn, columns func(db.Table) []db.Column) string {
	q := c.QuoteIdent
	var sel []string
	for i, r := range s.rels() {
		cols := columns(r.table)
		if len(cols) == 0 {
			sel = append(sel, q(r.alias)+".*")
			continue
		}
		for _, col := range cols {
			expr := q(r.alias) + "." + q(col.Name)
			if i > 0 {
				expr += " AS " + q(r.alias+"."+col.Name)
			}
			sel = append(sel, expr)
		}
	}
	var b strings.Builder
	b.WriteString("SELECT ")
	b.WriteString(strings.Join(sel, ", "))
	b.WriteString(" FROM ")
	if s.baseWhere != "" {
		b.WriteString("(SELECT * FROM " + c.QualifiedName(s.base.table) + " WHERE " + s.baseWhere + ")")
	} else {
		b.WriteString(c.QualifiedName(s.base.table))
	}
	b.WriteString(" AS " + q(s.base.alias))
	for _, st := range s.steps {
		b.WriteString(" " + st.kind + " JOIN " + c.QualifiedName(st.rel.table) + " AS " + q(st.rel.alias) + " ON ")
		for i := range st.leftCols {
			if i > 0 {
				b.WriteString(" AND ")
			}
			b.WriteString(q(st.leftAlias) + "." + q(st.leftCols[i]) + " = " + q(st.rel.alias) + "." + q(st.rightCols[i]))
		}
	}
	return b.String()
}

// display is the readable form shown in the status bar.
func (s *joinSpec) display(c *db.Conn) string {
	var b strings.Builder
	b.WriteString("SELECT * FROM ")
	name := c.DisplayName(s.base.table)
	if s.baseLabel != "" {
		b.WriteString("(" + name + " WHERE " + s.baseLabel + ") " + s.base.alias)
	} else {
		b.WriteString(name)
	}
	for _, st := range s.steps {
		b.WriteString(" " + st.kind + " JOIN " + c.DisplayName(st.rel.table))
		if st.rel.alias != st.rel.table.Name {
			b.WriteString(" " + st.rel.alias)
		}
		b.WriteString(" ON " + st.on())
	}
	return b.String()
}

func (st joinStep) on() string {
	var parts []string
	for i := range st.leftCols {
		parts = append(parts, st.leftAlias+"."+st.leftCols[i]+" = "+st.rel.alias+"."+st.rightCols[i])
	}
	return strings.Join(parts, " AND ")
}

// joinCandidate is a table that can be joined to a relation of the spec.
type joinCandidate struct {
	from     joinRel
	target   db.Table
	fromCols []string
	toCols   []string
	outgoing bool // from references target (vs. target references from)
	fk       string
}

func fkKey(fk db.ForeignKey) string { return fk.Table.Key() + "\x00" + fk.Name }

// joinCandidates lists the foreign-key joins available from spec: tables
// referenced by one of its relations (→) first, then tables referencing
// them (←).
func (a *App) joinCandidates(spec *joinSpec) []joinCandidate {
	var out, in []joinCandidate
	for _, r := range spec.rels() {
		for _, fk := range a.fks {
			if spec.usesFK(fkKey(fk)) {
				continue
			}
			if fk.Table.Key() == r.table.Key() {
				out = append(out, joinCandidate{from: r, target: fk.RefTable, fromCols: fk.Columns, toCols: fk.RefColumns, outgoing: true, fk: fkKey(fk)})
			}
			if fk.RefTable.Key() == r.table.Key() {
				in = append(in, joinCandidate{from: r, target: fk.Table, fromCols: fk.RefColumns, toCols: fk.Columns, fk: fkKey(fk)})
			}
		}
	}
	return append(out, in...)
}

func (a *App) joinStepFor(spec *joinSpec, cand joinCandidate, kind string) joinStep {
	return joinStep{
		kind:      kind,
		rel:       joinRel{table: cand.target, alias: spec.aliasFor(cand.target)},
		leftAlias: cand.from.alias,
		leftCols:  cand.fromCols,
		rightCols: cand.toCols,
		fk:        cand.fk,
	}
}

func (a *App) joinItems(spec *joinSpec, cands []joinCandidate) []finderItem {
	items := make([]finderItem, len(cands))
	for i, c := range cands {
		alias := spec.aliasFor(c.target)
		var on []string
		for j := range c.fromCols {
			on = append(on, c.from.alias+"."+c.fromCols[j]+" = "+alias+"."+c.toCols[j])
		}
		arrow := "→ "
		if !c.outgoing {
			arrow = "← "
		}
		items[i] = finderItem{name: a.conn.DisplayName(c.target), tag: arrow + strings.Join(on, " AND ")}
	}
	return items
}

// ---------------------------------------------------------------------------
// app wiring

type fksMsg struct {
	fks []db.ForeignKey
	err error
}

func (a *App) loadForeignKeys() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		fks, err := a.conn.ForeignKeys(ctx)
		return fksMsg{fks, err}
	}
}

func (a *App) handleFKs(msg fksMsg) {
	a.fks, a.fksErr, a.fksLoaded = msg.fks, msg.err, true
	if f := a.finder; f != nil && f.kind == finderJoins {
		f.joinCands = a.joinCandidates(f.joinSpec)
		f.setItems(a.joinItems(f.joinSpec, f.joinCands), false)
	}
}

// openJoinFinder lists the foreign-key joins available from v.
func (a *App) openJoinFinder(v *tableView) tea.Cmd {
	var spec *joinSpec
	switch {
	case v.join != nil:
		spec = v.join // add another join to the chain
	case v.hasTable:
		spec = &joinSpec{base: joinRel{table: v.table, alias: v.table.Name}}
		if w := v.fullWhere(a.conn); w != "" {
			spec.baseWhere = w
			spec.baseLabel = v.where
			if v.search != "" {
				spec.baseLabel = strings.TrimSpace(v.where + fmt.Sprintf(" search %q", v.search))
			}
		}
	default:
		return a.setFlash("joins start from a table (open one with ctrl+p)", false)
	}
	if a.fksErr != nil {
		return a.setFlash("could not load foreign keys: "+a.fksErr.Error(), true)
	}
	cands := a.joinCandidates(spec)
	if a.fksLoaded && len(cands) == 0 {
		return a.setFlash("no foreign keys to or from "+spec.title(), false)
	}
	f := newFinder(finderJoins, "", "search tables to join…", a.joinItems(spec, cands))
	f.joinSrc, f.joinSpec, f.joinCands = v, spec, cands
	a.finder = f
	a.updateJoinTitle()
	return nil
}

func (a *App) updateJoinTitle() {
	f := a.finder
	kind := joinKindsFor(a.conn)[f.joinKind]
	f.title = "join · " + kind
	f.footer = keyHints("enter", "join", "tab", "join type", "esc", "cancel")
}

// joinFinderKey handles keys specific to the join finder.
func (a *App) joinFinderKey(k string) (tea.Cmd, bool) {
	f := a.finder
	kinds := joinKindsFor(a.conn)
	switch k {
	case "tab":
		f.joinKind = (f.joinKind + 1) % len(kinds)
		a.updateJoinTitle()
		return nil, true
	case "shift+tab":
		f.joinKind = (f.joinKind + len(kinds) - 1) % len(kinds)
		a.updateJoinTitle()
		return nil, true
	case "enter":
		i, ok := f.selected()
		if !ok || i >= len(f.joinCands) {
			return nil, true
		}
		a.finder = nil
		return a.runJoin(f.joinSrc, f.joinSpec, f.joinCands[i], kinds[f.joinKind]), true
	}
	return nil, false
}

func (a *App) runJoin(src *tableView, spec *joinSpec, cand joinCandidate, kind string) tea.Cmd {
	next := spec.with(a.joinStepFor(spec, cand, kind))
	v := &tableView{
		rawSQL:  next.sql(a.conn, a.columnsOf),
		join:    next,
		name:    next.title(),
		loading: true,
	}
	if src.join != nil {
		// Chained join: the previous output columns keep their names, so a
		// filter or search on them still applies.
		v.where, v.search, v.searchCols = src.where, src.search, src.searchCols
		v.grid.highlight = src.search
	}
	a.push(v)
	return a.loadPage(v, 0)
}

// renderJoinPreview shows the SQL a join would run and the joined table's
// columns.
func (a *App) renderJoinPreview(idx, w, h int) string {
	f := a.finder
	if idx >= len(f.joinCands) {
		return ""
	}
	cand := f.joinCands[idx]
	next := f.joinSpec.with(a.joinStepFor(f.joinSpec, cand, joinKindsFor(a.conn)[f.joinKind]))
	var b strings.Builder
	b.WriteString(sTitle.Render(a.conn.DisplayName(cand.target)))
	if cand.outgoing {
		b.WriteString(sMuted.Render("  referenced by " + cand.from.alias))
	} else {
		b.WriteString(sMuted.Render("  references " + cand.from.alias))
	}
	b.WriteString("\n\n")
	sql := wrapText(next.display(a.conn), w)
	b.WriteString(highlightSQL(sql) + "\n\n")
	used := strings.Count(sql, "\n") + 4
	for i, c := range a.columnsOf(cand.target) {
		if used+i >= h-1 {
			b.WriteString(sMuted.Render("…"))
			break
		}
		line := sText.Render(c.Name) + "  " + sSubtle.Render(strings.ToLower(c.Type))
		b.WriteString(ansi.Truncate(line, w, "…") + "\n")
	}
	return b.String()
}
