package db

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseDSN(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "x.db")
	mk, _ := sql.Open("sqlite", "file:"+file)
	if _, err := mk.Exec("CREATE TABLE t (id INTEGER)"); err != nil {
		t.Fatal(err)
	}
	mk.Close()

	cases := []struct {
		in     string
		kind   Kind
		source string
		err    bool
	}{
		{in: "postgres://u:p@localhost:5432/shop?sslmode=disable", kind: Postgres, source: "postgres://u:p@localhost:5432/shop?sslmode=disable"},
		{in: "postgresql://localhost/shop", kind: Postgres, source: "postgresql://localhost/shop"},
		{in: "host=localhost dbname=shop", kind: Postgres, source: "host=localhost dbname=shop"},
		{in: "mysql://root:secret@db:3307/shop", kind: MySQL, source: "root:secret@tcp(db:3307)/shop?parseTime=true"},
		{in: "mysql://root@db/shop?tls=true", kind: MySQL, source: "root@tcp(db:3306)/shop?parseTime=true&tls=true"},
		{in: file, kind: SQLite, source: "file:" + file},
		{in: "sqlite://" + file, kind: SQLite, source: "file:" + file},
		{in: "sqlite:" + file, kind: SQLite, source: "file:" + file},
		{in: "file:" + file + "?mode=ro", kind: SQLite, source: "file:" + file + "?mode=ro"},
		{in: filepath.Join(dir, "missing.db"), err: true},
		{in: "what-is-this", err: true},
	}
	for _, c := range cases {
		kind, _, source, _, err := parseDSN(c.in)
		if c.err {
			if err == nil {
				t.Errorf("%q: expected error", c.in)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: unexpected error %v", c.in, err)
			continue
		}
		if kind != c.kind || source != c.source {
			t.Errorf("%q: got (%v, %q), want (%v, %q)", c.in, kind, source, c.kind, c.source)
		}
	}
}

func TestFirstWordAndIsSelect(t *testing.T) {
	cases := map[string]bool{
		"select 1":                             true,
		"  SELECT * FROM t":                    true,
		"(select 1)":                           true,
		"with x as (select 1) select * from x": true,
		"update t set a = 1":                   false,
		"pragma table_info(t)":                 false,
		"":                                     false,
	}
	for q, want := range cases {
		if got := IsSelect(q); got != want {
			t.Errorf("IsSelect(%q) = %v, want %v", q, got, want)
		}
	}
	if !ReturnsRows("pragma table_info(t)") || !ReturnsRows("insert into t values (1) returning id") || ReturnsRows("delete from t") {
		t.Error("ReturnsRows misclassified a statement")
	}
}

// openFixture creates a small SQLite database for tests.
func openFixture(t *testing.T) *Conn {
	t.Helper()
	file := filepath.Join(t.TempDir(), "fixture.db")
	raw, err := sql.Open("sqlite", "file:"+file)
	if err != nil {
		t.Fatal(err)
	}
	stmts := []string{
		`CREATE TABLE people (id INTEGER PRIMARY KEY, name TEXT NOT NULL, age INTEGER, active BOOLEAN, note TEXT)`,
		`CREATE VIEW adults AS SELECT * FROM people WHERE age >= 18`,
		`CREATE TABLE "weird ""name""" (x INTEGER)`,
	}
	for i := 1; i <= 450; i++ {
		var note any = "NULL"
		if i%3 == 0 {
			note = fmt.Sprintf("'line one\nline two %d'", i)
		}
		stmts = append(stmts, fmt.Sprintf(`INSERT INTO people VALUES (%d, 'person %d', %d, %d, %v)`, i, i, i%90, i%2, note))
	}
	for _, s := range stmts {
		if _, err := raw.Exec(s); err != nil {
			t.Fatalf("%v: %s", err, s)
		}
	}
	raw.Close()
	c, err := Open(context.Background(), file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func TestSQLiteBrowse(t *testing.T) {
	c := openFixture(t)
	ctx := context.Background()

	tables, err := c.Tables(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tb := range tables {
		names = append(names, c.DisplayName(tb)+":"+tb.Type)
	}
	if got := strings.Join(names, ","); got != `adults:view,people:table,weird "name":table` {
		t.Fatalf("tables = %s", got)
	}

	people := tables[1]
	cols, err := c.Columns(ctx, people)
	if err != nil {
		t.Fatal(err)
	}
	if len(cols) != 5 || !cols[0].PK || cols[1].Name != "name" || !cols[1].NotNull {
		t.Fatalf("columns = %+v", cols)
	}

	q := c.SelectQuery(c.QualifiedName(people), "age > 80", "id", true)
	if q != `SELECT * FROM "people" WHERE age > 80 ORDER BY "id" DESC` {
		t.Fatalf("query = %s", q)
	}
	res, err := c.Page(ctx, q, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rows) != 10 || !res.HasMore || res.Rows[0][0].Val != "449" {
		t.Fatalf("page: %d rows, more=%v, first=%v", len(res.Rows), res.HasMore, res.Rows[0])
	}
	n, err := c.Count(ctx, c.CountQuery(c.QualifiedName(people), "age > 80"))
	if err != nil || n != 45 {
		t.Fatalf("count = %d, %v", n, err)
	}

	// Paging the last page.
	res, err = c.Page(ctx, c.SelectQuery(c.QualifiedName(people), "", "", false), 200, 400)
	if err != nil || len(res.Rows) != 50 || res.HasMore {
		t.Fatalf("last page: %d rows, more=%v, err=%v", len(res.Rows), res.HasMore, err)
	}

	// NULLs and the weird table name.
	res, err = c.Page(ctx, c.SelectQuery(c.QualifiedName(tables[2]), "", "", false), 10, 0)
	if err != nil || len(res.Rows) != 0 {
		t.Fatalf("weird table: %v %v", res, err)
	}
	res, err = c.Exec(ctx, "SELECT note FROM people WHERE id IN (1, 3) ORDER BY id", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Rows[0][0].Null || res.Rows[1][0].Val != "line one\nline two 3" {
		t.Fatalf("cells = %+v", res.Rows)
	}

	// Subquery wrapping of ad-hoc SQL.
	sub := c.Subquery("SELECT age, count(*) AS n FROM people GROUP BY age")
	res, err = c.Page(ctx, c.SelectQuery(sub, "n >= 5", "age", false), 100, 0)
	if err != nil || len(res.Rows) != 90 {
		t.Fatalf("subquery: %v %v", res, err)
	}
}

func TestSearchAndAllColumns(t *testing.T) {
	c := openFixture(t)
	ctx := context.Background()
	tables, _ := c.Tables(ctx)
	people := tables[1]

	cond := c.SearchCondition([]string{"id", "name", "note", "name"}, "TWO 3")
	if strings.Count(cond, "CAST(") != 3 {
		t.Fatalf("duplicate columns should be searched once: %s", cond)
	}
	res, err := c.Page(ctx, c.SelectQuery(c.QualifiedName(people), cond, "id", false), 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	// "line one\nline two 3" and ids 30, 33, 36 ... contain "two 3" only for id 3, 30..39 with notes.
	for _, r := range res.Rows {
		if !strings.Contains(strings.ToLower(r[4].Val), "two 3") {
			t.Fatalf("unexpected match %v", r)
		}
	}
	if len(res.Rows) == 0 {
		t.Fatal("expected matches")
	}

	// Wildcards and quotes in the term are literal.
	for _, term := range []string{"%", "_", "it's", "!"} {
		cond := c.SearchCondition([]string{"name"}, term)
		res, err := c.Page(ctx, c.SelectQuery(c.QualifiedName(people), cond, "", false), 10, 0)
		if err != nil || len(res.Rows) != 0 {
			t.Fatalf("term %q: %d rows, err %v (%s)", term, len(res.Rows), err, cond)
		}
	}
	if got := AndWhere("a = 1", "b = 2 OR c = 3"); got != "(a = 1) AND (b = 2 OR c = 3)" {
		t.Fatal(got)
	}

	all, err := c.AllColumns(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(all[people.Key()]) != 5 || len(all[tables[0].Key()]) != 5 {
		t.Fatalf("all columns = %v", all)
	}
}

func TestFloatFormatting(t *testing.T) {
	for in, want := range map[float64]string{28388.579999999998: "28388.58", 0.1 + 0.2: "0.3", 42: "42", 1.5e-7: "1.5e-07"} {
		if got := toCell(in).Val; got != want {
			t.Errorf("%v -> %s, want %s", in, got, want)
		}
	}
}
