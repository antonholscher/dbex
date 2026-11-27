// Package db wraps database/sql with the small amount of dialect knowledge
// dbex needs: detecting the driver from a connection string, listing tables,
// describing columns and running paged SELECTs.
package db

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	_ "github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"
)

// Kind identifies the database engine behind a connection.
type Kind int

const (
	Postgres Kind = iota
	SQLite
	MySQL
)

func (k Kind) String() string {
	switch k {
	case Postgres:
		return "postgres"
	case SQLite:
		return "sqlite"
	case MySQL:
		return "mysql"
	}
	return "unknown"
}

// Table is a table-like relation (table, view, materialized view...).
type Table struct {
	Schema string
	Name   string
	Type   string // "table", "view", "matview", "foreign", "partitioned"
}

// Key uniquely identifies a table within a connection.
func (t Table) Key() string { return t.Schema + "\x00" + t.Name }

// Column describes a single column of a table.
type Column struct {
	Name    string
	Type    string
	NotNull bool
	PK      bool
}

// Cell is one scanned value, already rendered to text.
type Cell struct {
	Val  string
	Null bool
}

// Result is the outcome of a query.
type Result struct {
	Columns  []string
	Types    []string
	Rows     [][]Cell
	HasMore  bool // more rows exist beyond what was fetched
	Affected int64
	Duration time.Duration
}

// Conn is an open database connection plus dialect information.
type Conn struct {
	DB            *sql.DB
	Kind          Kind
	Label         string // human readable description, e.g. "postgres · shop@localhost"
	defaultSchema string
}

// Open detects the database type from dsn, connects and pings it.
func Open(ctx context.Context, dsn string) (*Conn, error) {
	kind, driver, source, label, err := parseDSN(dsn)
	if err != nil {
		return nil, err
	}
	sqlDB, err := sql.Open(driver, source)
	if err != nil {
		return nil, err
	}
	sqlDB.SetMaxOpenConns(4)
	if kind == SQLite {
		// SQLite does not like concurrent writers; reads are fine but keep it simple.
		sqlDB.SetMaxOpenConns(1)
	}
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := sqlDB.PingContext(pctx); err != nil {
		sqlDB.Close()
		return nil, fmt.Errorf("connecting to %s: %w", kind, err)
	}
	c := &Conn{DB: sqlDB, Kind: kind, Label: label}
	switch kind {
	case Postgres:
		var s sql.NullString
		_ = sqlDB.QueryRowContext(pctx, "SELECT current_schema()").Scan(&s)
		c.defaultSchema = s.String
		if c.defaultSchema == "" {
			c.defaultSchema = "public"
		}
	case MySQL:
		var s sql.NullString
		_ = sqlDB.QueryRowContext(pctx, "SELECT DATABASE()").Scan(&s)
		c.defaultSchema = s.String
	case SQLite:
		c.defaultSchema = "main"
	}
	return c, nil
}

// Close closes the underlying pool.
func (c *Conn) Close() error { return c.DB.Close() }

func parseDSN(dsn string) (kind Kind, driver, source, label string, err error) {
	dsn = strings.TrimSpace(dsn)
	lower := strings.ToLower(dsn)
	switch {
	case strings.HasPrefix(lower, "postgres://"), strings.HasPrefix(lower, "postgresql://"):
		u, perr := url.Parse(dsn)
		label = "postgres"
		if perr == nil {
			db := strings.TrimPrefix(u.Path, "/")
			label = fmt.Sprintf("postgres · %s@%s", db, u.Host)
		}
		return Postgres, "pgx", dsn, label, nil

	case strings.HasPrefix(lower, "mysql://"), strings.HasPrefix(lower, "mariadb://"):
		u, perr := url.Parse(dsn)
		if perr != nil {
			return 0, "", "", "", fmt.Errorf("invalid mysql url: %w", perr)
		}
		host := u.Host
		if host == "" {
			host = "localhost:3306"
		} else if u.Port() == "" {
			host += ":3306"
		}
		auth := ""
		if u.User != nil {
			auth = u.User.Username()
			if p, ok := u.User.Password(); ok {
				auth += ":" + p
			}
			auth += "@"
		}
		q := u.Query()
		if q.Get("parseTime") == "" {
			q.Set("parseTime", "true")
		}
		db := strings.TrimPrefix(u.Path, "/")
		source = fmt.Sprintf("%stcp(%s)/%s?%s", auth, host, db, q.Encode())
		return MySQL, "mysql", source, fmt.Sprintf("mysql · %s@%s", db, u.Host), nil

	case strings.HasPrefix(lower, "sqlite://"), strings.HasPrefix(lower, "sqlite3://"), strings.HasPrefix(lower, "sqlite:"), strings.HasPrefix(lower, "file:"):
		path := dsn
		for _, p := range []string{"sqlite3://", "sqlite://", "sqlite:"} {
			if strings.HasPrefix(lower, p) {
				path = dsn[len(p):]
				break
			}
		}
		return openSQLitePath(path)

	case strings.Contains(dsn, "host=") || strings.Contains(dsn, "dbname="):
		// libpq key/value style connection string.
		return Postgres, "pgx", dsn, "postgres", nil
	}

	// Fall back to treating the argument as a SQLite file path.
	if _, statErr := os.Stat(dsn); statErr == nil {
		return openSQLitePath(dsn)
	}
	ext := strings.ToLower(filepath.Ext(dsn))
	if ext == ".db" || ext == ".sqlite" || ext == ".sqlite3" {
		return 0, "", "", "", fmt.Errorf("sqlite file %q does not exist", dsn)
	}
	return 0, "", "", "", fmt.Errorf("could not detect database type of %q (use postgres://, mysql://, sqlite:// or a path to a .db file)", dsn)
}

func openSQLitePath(path string) (Kind, string, string, string, error) {
	file := path
	if strings.HasPrefix(file, "file:") {
		file = strings.TrimPrefix(file, "file:")
	}
	if i := strings.IndexByte(file, '?'); i >= 0 {
		file = file[:i]
	}
	if file != ":memory:" {
		if _, err := os.Stat(file); err != nil {
			return 0, "", "", "", fmt.Errorf("sqlite file %q: %w", file, err)
		}
	}
	source := path
	if !strings.HasPrefix(source, "file:") {
		source = "file:" + source
	}
	return SQLite, "sqlite", source, "sqlite · " + filepath.Base(file), nil
}

// QuoteIdent quotes an identifier for this dialect.
func (c *Conn) QuoteIdent(s string) string {
	if c.Kind == MySQL {
		return "`" + strings.ReplaceAll(s, "`", "``") + "`"
	}
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

// QualifiedName returns the quoted, schema-qualified name of t.
func (c *Conn) QualifiedName(t Table) string {
	if t.Schema == "" || t.Schema == c.defaultSchema {
		return c.QuoteIdent(t.Name)
	}
	return c.QuoteIdent(t.Schema) + "." + c.QuoteIdent(t.Name)
}

// DisplayName returns a readable name: "users" or "analytics.events".
func (c *Conn) DisplayName(t Table) string {
	if t.Schema == "" || t.Schema == c.defaultSchema {
		return t.Name
	}
	return t.Schema + "." + t.Name
}

// Tables lists the user tables and views in the database.
func (c *Conn) Tables(ctx context.Context) ([]Table, error) {
	var q string
	switch c.Kind {
	case Postgres:
		q = `SELECT n.nspname, c.relname,
		       CASE c.relkind WHEN 'r' THEN 'table' WHEN 'v' THEN 'view' WHEN 'm' THEN 'matview'
		                      WHEN 'f' THEN 'foreign' WHEN 'p' THEN 'partitioned' END
		     FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		     WHERE c.relkind IN ('r','v','m','f','p')
		       AND NOT c.relispartition
		       AND n.nspname NOT IN ('pg_catalog','information_schema')
		       AND n.nspname NOT LIKE 'pg_toast%'
		       AND n.nspname NOT LIKE 'pg_temp%'
		     ORDER BY (n.nspname = current_schema()) DESC, n.nspname, c.relname`
	case SQLite:
		q = `SELECT 'main', name, type FROM sqlite_master
		     WHERE type IN ('table','view') AND name NOT LIKE 'sqlite_%'
		     ORDER BY name`
	case MySQL:
		q = `SELECT table_schema, table_name,
		       CASE table_type WHEN 'VIEW' THEN 'view' ELSE 'table' END
		     FROM information_schema.tables
		     WHERE table_schema NOT IN ('mysql','information_schema','performance_schema','sys')
		       AND (DATABASE() IS NULL OR table_schema = DATABASE())
		     ORDER BY table_schema, table_name`
	}
	rows, err := c.DB.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Table
	for rows.Next() {
		var t Table
		if err := rows.Scan(&t.Schema, &t.Name, &t.Type); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Columns describes the columns of t.
func (c *Conn) Columns(ctx context.Context, t Table) ([]Column, error) {
	var (
		rows *sql.Rows
		err  error
	)
	switch c.Kind {
	case Postgres:
		rows, err = c.DB.QueryContext(ctx, `
			SELECT a.attname, format_type(a.atttypid, a.atttypmod), a.attnotnull,
			       COALESCE((SELECT true FROM pg_index i
			                 WHERE i.indrelid = a.attrelid AND i.indisprimary
			                   AND a.attnum = ANY(i.indkey)), false)
			FROM pg_attribute a
			WHERE a.attrelid = $1::regclass AND a.attnum > 0 AND NOT a.attisdropped
			ORDER BY a.attnum`, c.QuoteIdent(t.Schema)+"."+c.QuoteIdent(t.Name))
	case SQLite:
		rows, err = c.DB.QueryContext(ctx,
			`SELECT name, type, "notnull", pk > 0 FROM pragma_table_info(?)`, t.Name)
	case MySQL:
		rows, err = c.DB.QueryContext(ctx, `
			SELECT column_name, column_type, is_nullable = 'NO', column_key = 'PRI'
			FROM information_schema.columns
			WHERE table_schema = ? AND table_name = ?
			ORDER BY ordinal_position`, t.Schema, t.Name)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Column
	for rows.Next() {
		var col Column
		if err := rows.Scan(&col.Name, &col.Type, &col.NotNull, &col.PK); err != nil {
			return nil, err
		}
		out = append(out, col)
	}
	return out, rows.Err()
}

// ForeignKey is a foreign key constraint: Table(Columns) references
// RefTable(RefColumns).
type ForeignKey struct {
	Name       string
	Table      Table
	Columns    []string
	RefTable   Table
	RefColumns []string
}

// ForeignKeys lists every foreign key in the database in one round trip.
func (c *Conn) ForeignKeys(ctx context.Context) ([]ForeignKey, error) {
	const sep = "\x1f"
	var q string
	switch c.Kind {
	case Postgres:
		q = `SELECT con.conname, ns.nspname, cl.relname, fns.nspname, fcl.relname,
		       string_agg(a.attname, E'\x1f' ORDER BY k.ord),
		       string_agg(fa.attname, E'\x1f' ORDER BY k.ord)
		     FROM pg_constraint con
		     JOIN pg_class cl ON cl.oid = con.conrelid
		     JOIN pg_namespace ns ON ns.oid = cl.relnamespace
		     JOIN pg_class fcl ON fcl.oid = con.confrelid
		     JOIN pg_namespace fns ON fns.oid = fcl.relnamespace
		     CROSS JOIN LATERAL unnest(con.conkey, con.confkey) WITH ORDINALITY AS k(col, fcol, ord)
		     JOIN pg_attribute a ON a.attrelid = con.conrelid AND a.attnum = k.col
		     JOIN pg_attribute fa ON fa.attrelid = con.confrelid AND fa.attnum = k.fcol
		     WHERE con.contype = 'f'
		     GROUP BY con.oid, con.conname, ns.nspname, cl.relname, fns.nspname, fcl.relname
		     ORDER BY ns.nspname, cl.relname, con.conname`
	case SQLite:
		// "to" is NULL when the key references the primary key implicitly;
		// that is resolved below.
		q = `SELECT 'fk_' || m.name || '_' || p.id, 'main', m.name, 'main', p."table",
		       group_concat(p."from", char(31)), group_concat(COALESCE(p."to", ''), char(31))
		     FROM sqlite_master m JOIN pragma_foreign_key_list(m.name) p
		     WHERE m.type = 'table'
		     GROUP BY m.name, p.id
		     ORDER BY m.name, p.id`
	case MySQL:
		q = `SELECT constraint_name, table_schema, table_name, referenced_table_schema, referenced_table_name,
		       GROUP_CONCAT(column_name ORDER BY ordinal_position SEPARATOR 0x1f),
		       GROUP_CONCAT(referenced_column_name ORDER BY ordinal_position SEPARATOR 0x1f)
		     FROM information_schema.key_column_usage
		     WHERE referenced_table_name IS NOT NULL
		       AND table_schema NOT IN ('mysql','information_schema','performance_schema','sys')
		       AND (DATABASE() IS NULL OR table_schema = DATABASE())
		     GROUP BY constraint_name, table_schema, table_name, referenced_table_schema, referenced_table_name
		     ORDER BY table_schema, table_name, constraint_name`
	}
	rows, err := c.DB.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ForeignKey
	for rows.Next() {
		var fk ForeignKey
		var cols, refCols string
		if err := rows.Scan(&fk.Name, &fk.Table.Schema, &fk.Table.Name, &fk.RefTable.Schema, &fk.RefTable.Name, &cols, &refCols); err != nil {
			return nil, err
		}
		fk.Columns = strings.Split(cols, sep)
		fk.RefColumns = strings.Split(refCols, sep)
		out = append(out, fk)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if c.Kind == SQLite {
		// Resolve implicit references to the primary key.
		for i := range out {
			fk := &out[i]
			if strings.Join(fk.RefColumns, "") != "" {
				continue
			}
			cols, err := c.Columns(ctx, fk.RefTable)
			if err != nil {
				return nil, err
			}
			fk.RefColumns = fk.RefColumns[:0]
			for _, col := range cols {
				if col.PK {
					fk.RefColumns = append(fk.RefColumns, col.Name)
				}
			}
		}
	}
	return out, nil
}

// AllColumns describes the columns of every table in one round trip, keyed
// by Table.Key. Used for completion and previews.
func (c *Conn) AllColumns(ctx context.Context) (map[string][]Column, error) {
	var q string
	switch c.Kind {
	case Postgres:
		q = `SELECT n.nspname, c.relname, a.attname, format_type(a.atttypid, a.atttypmod), a.attnotnull,
		       COALESCE((SELECT true FROM pg_index i
		                 WHERE i.indrelid = a.attrelid AND i.indisprimary
		                   AND a.attnum = ANY(i.indkey)), false)
		     FROM pg_attribute a
		     JOIN pg_class c ON c.oid = a.attrelid
		     JOIN pg_namespace n ON n.oid = c.relnamespace
		     WHERE c.relkind IN ('r','v','m','f','p') AND NOT c.relispartition
		       AND a.attnum > 0 AND NOT a.attisdropped
		       AND n.nspname NOT IN ('pg_catalog','information_schema')
		       AND n.nspname NOT LIKE 'pg_toast%' AND n.nspname NOT LIKE 'pg_temp%'
		     ORDER BY n.nspname, c.relname, a.attnum`
	case SQLite:
		q = `SELECT 'main', m.name, p.name, p.type, p."notnull", p.pk > 0
		     FROM sqlite_master m JOIN pragma_table_info(m.name) p
		     WHERE m.type IN ('table','view') AND m.name NOT LIKE 'sqlite_%'
		     ORDER BY m.name, p.cid`
	case MySQL:
		q = `SELECT table_schema, table_name, column_name, column_type, is_nullable = 'NO', column_key = 'PRI'
		     FROM information_schema.columns
		     WHERE table_schema NOT IN ('mysql','information_schema','performance_schema','sys')
		       AND (DATABASE() IS NULL OR table_schema = DATABASE())
		     ORDER BY table_schema, table_name, ordinal_position`
	}
	rows, err := c.DB.QueryContext(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]Column{}
	for rows.Next() {
		var t Table
		var col Column
		if err := rows.Scan(&t.Schema, &t.Name, &col.Name, &col.Type, &col.NotNull, &col.PK); err != nil {
			return nil, err
		}
		out[t.Key()] = append(out[t.Key()], col)
	}
	return out, rows.Err()
}

// SearchCondition builds a WHERE condition matching rows where any of cols
// contains term (case-insensitive), e.g. for quick search.
func (c *Conn) SearchCondition(cols []string, term string) string {
	r := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_", "'", "''")
	lit := r.Replace(term)
	if c.Kind == MySQL {
		lit = strings.ReplaceAll(lit, `\`, `\\`)
	}
	pattern := "'%" + lit + "%'"
	seen := map[string]bool{}
	var parts []string
	for _, col := range cols {
		if seen[col] {
			continue
		}
		seen[col] = true
		q := c.QuoteIdent(col)
		switch c.Kind {
		case Postgres:
			parts = append(parts, fmt.Sprintf("CAST(%s AS TEXT) ILIKE %s ESCAPE '!'", q, pattern))
		case MySQL:
			parts = append(parts, fmt.Sprintf("CAST(%s AS CHAR) LIKE %s ESCAPE '!'", q, pattern))
		default:
			parts = append(parts, fmt.Sprintf("CAST(%s AS TEXT) LIKE %s ESCAPE '!'", q, pattern))
		}
	}
	if len(parts) == 0 {
		return "1 = 0"
	}
	return strings.Join(parts, " OR ")
}

// AndWhere combines two WHERE conditions.
func AndWhere(a, b string) string {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	switch {
	case a == "":
		return b
	case b == "":
		return a
	}
	return "(" + a + ") AND (" + b + ")"
}

// Subquery turns a SELECT statement into a FROM expression so it can be
// filtered, sorted and paged like a table.
func (c *Conn) Subquery(query string) string {
	return "(" + query + ") AS dbex_q"
}

// SelectQuery builds the SELECT statement used to browse a relation. from is
// a quoted table name or a Subquery. It does not include LIMIT/OFFSET.
func (c *Conn) SelectQuery(from, where, orderBy string, desc bool) string {
	var b strings.Builder
	b.WriteString("SELECT * FROM ")
	b.WriteString(from)
	if w := strings.TrimSpace(where); w != "" {
		b.WriteString(" WHERE ")
		b.WriteString(w)
	}
	if orderBy != "" {
		b.WriteString(" ORDER BY ")
		b.WriteString(c.QuoteIdent(orderBy))
		if desc {
			b.WriteString(" DESC")
		}
	}
	return b.String()
}

// CountQuery builds a COUNT(*) query matching SelectQuery.
func (c *Conn) CountQuery(from, where string) string {
	q := "SELECT count(*) FROM " + from
	if w := strings.TrimSpace(where); w != "" {
		q += " WHERE " + w
	}
	return q
}

// IsSelect reports whether query is a statement that can be wrapped in a
// subquery (and therefore filtered, sorted and paged).
func IsSelect(query string) bool {
	f := strings.ToLower(firstWord(query))
	return f == "select" || f == "with" || f == "values" || f == "table"
}

// ReturnsRows reports whether query is expected to produce a result set.
func ReturnsRows(query string) bool {
	switch strings.ToLower(firstWord(query)) {
	case "select", "with", "values", "table", "show", "pragma", "explain", "describe", "desc":
		return true
	}
	return strings.Contains(strings.ToLower(query), "returning ")
}

func firstWord(s string) string {
	s = strings.TrimLeft(s, " \t\r\n(")
	for i, r := range s {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '(' || r == ';' {
			return s[:i]
		}
	}
	return s
}

// Page runs query with LIMIT/OFFSET appended and returns up to limit rows.
func (c *Conn) Page(ctx context.Context, query string, limit, offset int) (*Result, error) {
	q := fmt.Sprintf("%s LIMIT %d OFFSET %d", query, limit+1, offset)
	res, err := c.run(ctx, q, limit+1)
	if err != nil {
		return nil, err
	}
	if len(res.Rows) > limit {
		res.Rows = res.Rows[:limit]
		res.HasMore = true
	}
	return res, nil
}

// Count runs a count query.
func (c *Conn) Count(ctx context.Context, query string) (int64, error) {
	var n int64
	err := c.DB.QueryRowContext(ctx, query).Scan(&n)
	return n, err
}

// Exec runs arbitrary SQL, returning at most maxRows rows.
func (c *Conn) Exec(ctx context.Context, query string, maxRows int) (*Result, error) {
	return c.run(ctx, query, maxRows)
}

func (c *Conn) run(ctx context.Context, query string, maxRows int) (*Result, error) {
	start := time.Now()
	rows, err := c.DB.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	res := &Result{Columns: cols, Types: make([]string, len(cols))}
	if cts, err := rows.ColumnTypes(); err == nil {
		for i, ct := range cts {
			res.Types[i] = strings.ToLower(ct.DatabaseTypeName())
		}
	}

	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if maxRows > 0 && len(res.Rows) >= maxRows {
			res.HasMore = true
			break
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		row := make([]Cell, len(cols))
		for i, v := range vals {
			if f, ok := v.(float64); ok && isFloat4(res.Types[i]) {
				// Format single-precision values without float64 noise.
				row[i] = Cell{Val: strconv.FormatFloat(f, 'g', -1, 32)}
				continue
			}
			row[i] = toCell(v)
		}
		res.Rows = append(res.Rows, row)
	}
	if err := rows.Err(); err != nil && !errors.Is(err, context.Canceled) {
		return nil, err
	}
	res.Duration = time.Since(start)
	return res, nil
}

func toCell(v any) Cell {
	switch x := v.(type) {
	case nil:
		return Cell{Null: true}
	case []byte:
		if utf8.Valid(x) {
			return Cell{Val: string(x)}
		}
		return Cell{Val: `\x` + hex.EncodeToString(x)}
	case string:
		return Cell{Val: x}
	case time.Time:
		return Cell{Val: formatTime(x)}
	case bool:
		if x {
			return Cell{Val: "true"}
		}
		return Cell{Val: "false"}
	case float64:
		// 15 significant digits hides binary noise such as 0.1+0.2.
		return Cell{Val: strconv.FormatFloat(x, 'g', 15, 64)}
	case float32:
		return Cell{Val: fmt.Sprintf("%g", x)}
	case [16]byte: // uuid
		return Cell{Val: fmt.Sprintf("%x-%x-%x-%x-%x", x[0:4], x[4:6], x[6:8], x[8:10], x[10:16])}
	default:
		return Cell{Val: fmt.Sprint(x)}
	}
}

func isFloat4(t string) bool { return t == "float4" || t == "float" }

func formatTime(t time.Time) string {
	if t.Hour() == 0 && t.Minute() == 0 && t.Second() == 0 && t.Nanosecond() == 0 {
		return t.Format("2006-01-02")
	}
	if t.Nanosecond() == 0 {
		if t.Location() == time.UTC {
			return t.Format("2006-01-02 15:04:05")
		}
		return t.Format("2006-01-02 15:04:05-07:00")
	}
	if t.Location() == time.UTC {
		return t.Format("2006-01-02 15:04:05.999999")
	}
	return t.Format("2006-01-02 15:04:05.999999-07:00")
}
