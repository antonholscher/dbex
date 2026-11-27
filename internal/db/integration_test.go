package db

import (
	"context"
	"os"
	"sort"
	"strings"
	"testing"
)

// These tests run against the playground databases (see scripts/seed).
// The SQLite one is in the repository; Postgres and MySQL are used when
// DBEX_TEST_POSTGRES / DBEX_TEST_MYSQL hold connection strings, e.g.
//
//	DBEX_TEST_POSTGRES=postgres://localhost/dbex_playground go test ./...
func playgrounds(t *testing.T) map[string]string {
	dsns := map[string]string{"sqlite": "../../playground/shop.db"}
	if s := os.Getenv("DBEX_TEST_POSTGRES"); s != "" {
		dsns["postgres"] = s
	}
	if s := os.Getenv("DBEX_TEST_MYSQL"); s != "" {
		dsns["mysql"] = s
	}
	return dsns
}

func TestPlaygroundForeignKeys(t *testing.T) {
	for name, dsn := range playgrounds(t) {
		t.Run(name, func(t *testing.T) {
			c, err := Open(context.Background(), dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			fks, err := c.ForeignKeys(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, fk := range fks {
				got = append(got, fk.Table.Name+"("+strings.Join(fk.Columns, ",")+")->"+fk.RefTable.Name+"("+strings.Join(fk.RefColumns, ",")+")")
			}
			sort.Strings(got)
			want := []string{
				"categories(parent_id)->categories(id)",
				"events(user_id)->users(id)",
				"order_items(order_id)->orders(id)",
				"order_items(product_id)->products(id)",
				"orders(user_id)->users(id)",
				"products(category_id)->categories(id)",
				"reviews(product_id)->products(id)",
				"reviews(user_id)->users(id)",
			}
			if strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Fatalf("foreign keys:\n%s", strings.Join(got, "\n"))
			}
		})
	}
}
