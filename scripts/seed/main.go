// Command seed creates a playground database with realistic-looking shop data.
//
//	go run ./scripts/seed -sqlite playground/shop.db
//	go run ./scripts/seed -dsn postgres://localhost/dbex_playground
//	go run ./scripts/seed -mysql 'user:pass@tcp(localhost:3306)/dbex_playground'
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"
	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"
)

var (
	firstNames = []string{"Alice", "Bob", "Carla", "David", "Elin", "Farah", "Gustav", "Hana", "Ivan", "Julia", "Karl", "Lena", "Mateo", "Nora", "Oskar", "Priya", "Quinn", "Rosa", "Sven", "Tara", "Umar", "Vera", "Wilma", "Xavier", "Yara", "Zoe"}
	lastNames  = []string{"Andersson", "Berg", "Chen", "Dubois", "Eriksson", "Fischer", "García", "Holm", "Ito", "Jensen", "Kowalski", "Lindqvist", "Müller", "Nilsson", "O'Brien", "Petrov", "Quist", "Rossi", "Svensson", "Tanaka"}
	countries  = []string{"SE", "NO", "DK", "FI", "DE", "FR", "ES", "IT", "GB", "US", "JP", "BR"}
	plans      = []string{"free", "free", "free", "pro", "pro", "team", "enterprise"}
	statuses   = []string{"pending", "paid", "paid", "shipped", "shipped", "shipped", "delivered", "delivered", "delivered", "cancelled", "refunded"}
	categories = []struct {
		name   string
		parent int
	}{
		{"Electronics", 0}, {"Laptops", 1}, {"Phones", 1}, {"Audio", 1},
		{"Home", 0}, {"Kitchen", 5}, {"Furniture", 5},
		{"Outdoors", 0}, {"Camping", 8}, {"Cycling", 8},
		{"Books", 0}, {"Fiction", 11}, {"Non-fiction", 11},
	}
	adjectives = []string{"Ultra", "Compact", "Pro", "Classic", "Smart", "Eco", "Rugged", "Silent", "Mini", "Deluxe", "Nordic", "Turbo"}
	nouns      = map[string][]string{
		"Laptops":     {"Laptop 13\"", "Laptop 15\"", "Notebook", "Ultrabook"},
		"Phones":      {"Phone", "Phone Max", "Phone Lite"},
		"Audio":       {"Headphones", "Earbuds", "Speaker", "Soundbar"},
		"Kitchen":     {"Kettle", "Espresso Machine", "Knife Set", "Blender", "Toaster"},
		"Furniture":   {"Desk", "Office Chair", "Bookshelf", "Lamp"},
		"Camping":     {"Tent", "Sleeping Bag", "Camp Stove", "Headlamp"},
		"Cycling":     {"Bike Helmet", "Bike Light", "Saddle", "Pump"},
		"Fiction":     {"Novel", "Short Stories", "Thriller"},
		"Non-fiction": {"Cookbook", "Biography", "Field Guide"},
	}
	reviewTitles = []string{"Love it!", "Does the job", "Not worth the price", "Exceeded expectations", "Broke after a week", "Solid purchase", "Meh", "Would buy again", "Five stars", "Disappointed"}
	reviewBodies = []string{
		"Arrived quickly and works exactly as described.",
		"Build quality is decent but the instructions were confusing.\nTook me an hour to set up.",
		"I've been using this every day for a month now and I have no complaints whatsoever. Highly recommended for anyone on the fence.",
		"Returned it. The color was nothing like the photos.",
		"Good value for money. Packaging could be better.",
		"Second one I've bought — the first one lasted three years.",
	}
	eventKinds = []string{"page_view", "page_view", "page_view", "click", "click", "search", "add_to_cart", "checkout", "login", "logout"}
	paths      = []string{"/", "/products", "/products/42", "/cart", "/checkout", "/account", "/search?q=tent", "/blog/how-to-camp"}
	agents     = []string{
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 14_5) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Safari/605.1.15",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0 Safari/537.36",
		"Mozilla/5.0 (X11; Linux x86_64; rv:127.0) Gecko/20100101 Firefox/127.0",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 Mobile/15E148",
	}
)

type seeder struct {
	db  *sql.DB
	pg  bool
	my  bool
	r   *rand.Rand
	ctx context.Context
}

func main() {
	sqlitePath := flag.String("sqlite", "", "path of SQLite file to (re)create")
	dsn := flag.String("dsn", "", "postgres connection string to seed (tables are dropped and recreated)")
	myDSN := flag.String("mysql", "", "mysql DSN (go-sql-driver format) to seed (tables are dropped and recreated)")
	flag.Parse()

	s := &seeder{r: rand.New(rand.NewPCG(42, 7)), ctx: context.Background()}
	var err error
	switch {
	case *sqlitePath != "":
		_ = os.Remove(*sqlitePath)
		s.db, err = sql.Open("sqlite", "file:"+*sqlitePath)
	case *dsn != "":
		s.pg = true
		s.db, err = sql.Open("pgx", *dsn)
	case *myDSN != "":
		s.my = true
		s.db, err = sql.Open("mysql", *myDSN)
	default:
		flag.Usage()
		os.Exit(2)
	}
	if err != nil {
		log.Fatal(err)
	}
	defer s.db.Close()

	start := time.Now()
	s.schema()
	tx, err := s.db.Begin()
	if err != nil {
		log.Fatal(err)
	}
	s.data(tx)
	if err := tx.Commit(); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("seeded in %s\n", time.Since(start).Round(time.Millisecond))
}

func (s *seeder) exec(q string, args ...any) {
	if _, err := s.db.ExecContext(s.ctx, q, args...); err != nil {
		log.Fatalf("%v\n%s", err, q)
	}
}

func (s *seeder) schema() {
	ts := "TIMESTAMP"
	json := "TEXT"
	if s.my {
		ts = "DATETIME"
		json = "JSON"
	}
	if s.pg {
		ts = "TIMESTAMPTZ"
		json = "JSONB"
		s.exec(`DROP SCHEMA IF EXISTS analytics CASCADE`)
	}
	if s.pg || s.my {
		for _, t := range []string{"order_summary"} {
			s.exec("DROP VIEW IF EXISTS " + t)
		}
		for _, t := range []string{"events", "reviews", "order_items", "orders", "products", "users", "categories"} {
			s.exec("DROP TABLE IF EXISTS " + t + " CASCADE")
		}
	}
	s.exec(`CREATE TABLE categories (
		id INTEGER PRIMARY KEY,
		name TEXT NOT NULL,
		parent_id INTEGER,
		FOREIGN KEY (parent_id) REFERENCES categories(id)
	)`)
	s.exec(`CREATE TABLE users (
		id INTEGER PRIMARY KEY,
		email VARCHAR(255) NOT NULL UNIQUE,
		name TEXT NOT NULL,
		country TEXT,
		plan TEXT NOT NULL DEFAULT 'free',
		is_active BOOLEAN NOT NULL DEFAULT TRUE,
		created_at ` + ts + ` NOT NULL,
		last_login_at ` + ts + `,
		bio TEXT
	)`)
	s.exec(`CREATE TABLE products (
		id INTEGER PRIMARY KEY,
		sku VARCHAR(64) NOT NULL UNIQUE,
		name TEXT NOT NULL,
		category_id INTEGER NOT NULL,
		price NUMERIC(10,2) NOT NULL,
		stock INTEGER NOT NULL,
		weight_kg REAL,
		description TEXT,
		FOREIGN KEY (category_id) REFERENCES categories(id)
	)`)
	s.exec(`CREATE TABLE orders (
		id INTEGER PRIMARY KEY,
		user_id INTEGER NOT NULL,
		status TEXT NOT NULL,
		created_at ` + ts + ` NOT NULL,
		shipped_at ` + ts + `,
		shipping_country TEXT,
		total NUMERIC(10,2) NOT NULL DEFAULT 0,
		FOREIGN KEY (user_id) REFERENCES users(id)
	)`)
	s.exec(`CREATE TABLE order_items (
		order_id INTEGER NOT NULL,
		product_id INTEGER NOT NULL,
		quantity INTEGER NOT NULL,
		unit_price NUMERIC(10,2) NOT NULL,
		PRIMARY KEY (order_id, product_id),
		FOREIGN KEY (order_id) REFERENCES orders(id),
		FOREIGN KEY (product_id) REFERENCES products(id)
	)`)
	s.exec(`CREATE TABLE reviews (
		id INTEGER PRIMARY KEY,
		product_id INTEGER NOT NULL,
		user_id INTEGER NOT NULL,
		rating INTEGER NOT NULL,
		title TEXT,
		body TEXT,
		created_at ` + ts + ` NOT NULL,
		FOREIGN KEY (product_id) REFERENCES products(id),
		FOREIGN KEY (user_id) REFERENCES users(id)
	)`)
	s.exec(`CREATE TABLE events (
		id INTEGER PRIMARY KEY,
		user_id INTEGER,
		session_id VARCHAR(16) NOT NULL,
		kind TEXT NOT NULL,
		path TEXT,
		payload ` + json + `,
		ip TEXT,
		user_agent TEXT,
		duration_ms INTEGER,
		occurred_at ` + ts + ` NOT NULL,
		FOREIGN KEY (user_id) REFERENCES users(id)
	)`)
	s.exec(`CREATE VIEW order_summary AS
		SELECT o.id AS order_id, u.email, o.status, count(oi.product_id) AS items,
		       sum(oi.quantity * oi.unit_price) AS amount, o.created_at
		FROM orders o
		JOIN users u ON u.id = o.user_id
		LEFT JOIN order_items oi ON oi.order_id = o.id
		GROUP BY o.id, u.email, o.status, o.created_at`)
	if s.pg {
		s.exec(`CREATE SCHEMA analytics`)
		s.exec(`CREATE TABLE analytics.daily_signups (
			day DATE PRIMARY KEY,
			signups INTEGER NOT NULL,
			by_country JSONB NOT NULL
		)`)
		s.exec(`CREATE TABLE analytics.experiments (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			name TEXT NOT NULL,
			variants TEXT[] NOT NULL,
			started_on DATE,
			config JSONB
		)`)
		s.exec(`CREATE MATERIALIZED VIEW analytics.revenue_by_country AS
			SELECT shipping_country AS country, count(*) AS orders, sum(total) AS revenue
			FROM orders GROUP BY 1`)
	}
}

func (s *seeder) ph(n int) string {
	parts := make([]string, n)
	for i := range parts {
		if s.pg {
			parts[i] = fmt.Sprintf("$%d", i+1)
		} else {
			parts[i] = "?"
		}
	}
	return strings.Join(parts, ", ")
}

// stmt converts time values to ISO-8601 text for SQLite, which has no native
// timestamp type.
type stmt struct {
	*sql.Stmt
	pg bool
}

func (st stmt) Exec(args ...any) (sql.Result, error) {
	if !st.pg {
		for i, a := range args {
			if t, ok := a.(time.Time); ok {
				if t.Hour() == 0 && t.Minute() == 0 && t.Second() == 0 {
					args[i] = t.Format("2006-01-02")
				} else {
					args[i] = t.Format("2006-01-02 15:04:05")
				}
			}
		}
	}
	return st.Stmt.Exec(args...)
}

func (s *seeder) prep(tx *sql.Tx, table string, cols ...string) stmt {
	q := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", table, strings.Join(cols, ", "), s.ph(len(cols)))
	st, err := tx.PrepareContext(s.ctx, q)
	if err != nil {
		log.Fatalf("%v\n%s", err, q)
	}
	return stmt{st, s.pg}
}

func must(_ sql.Result, err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func (s *seeder) pick(xs []string) string { return xs[s.r.IntN(len(xs))] }

func (s *seeder) data(tx *sql.Tx) {
	base := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	randTime := func(after time.Time, maxDays int) time.Time {
		return after.Add(time.Duration(s.r.Int64N(int64(maxDays) * 24 * int64(time.Hour)))).Truncate(time.Second)
	}

	st := s.prep(tx, "categories", "id", "name", "parent_id")
	catByName := map[string]int{}
	for i, c := range categories {
		var parent any
		if c.parent != 0 {
			parent = c.parent
		}
		must(st.Exec(i+1, c.name, parent))
		catByName[c.name] = i + 1
	}

	const nUsers = 250
	userCreated := make([]time.Time, nUsers+1)
	st = s.prep(tx, "users", "id", "email", "name", "country", "plan", "is_active", "created_at", "last_login_at", "bio")
	for i := 1; i <= nUsers; i++ {
		first, last := s.pick(firstNames), s.pick(lastNames)
		email := fmt.Sprintf("%s.%s%d@example.com", strings.ToLower(first), strings.ToLower(strings.ReplaceAll(last, "'", "")), i)
		created := randTime(base, 600)
		userCreated[i] = created
		var lastLogin, bio, country any
		if s.r.IntN(5) > 0 {
			lastLogin = randTime(created, 60)
		}
		if s.r.IntN(3) == 0 {
			bio = fmt.Sprintf("%s from %s. Likes %s.", first, s.pick(countries), strings.ToLower(s.pick([]string{"hiking", "coffee", "sci-fi", "cycling", "baking", "chess"})))
		}
		if s.r.IntN(15) > 0 {
			country = s.pick(countries)
		}
		must(st.Exec(i, email, first+" "+last, country, s.pick(plans), s.r.IntN(10) > 0, created, lastLogin, bio))
	}

	type product struct {
		price float64
	}
	var products []product
	st = s.prep(tx, "products", "id", "sku", "name", "category_id", "price", "stock", "weight_kg", "description")
	pid := 0
	for _, c := range categories {
		for _, n := range nouns[c.name] {
			for k := 0; k < 3; k++ {
				pid++
				name := s.pick(adjectives) + " " + n
				price := float64(s.r.IntN(150000)+499) / 100
				var weight, desc any
				if s.r.IntN(4) > 0 {
					weight = float64(s.r.IntN(5000)+50) / 1000
				}
				if s.r.IntN(3) > 0 {
					desc = fmt.Sprintf("The %s is our %s %s. Ships in %d days.", name, s.pick([]string{"best-selling", "newest", "most affordable", "award-winning"}), strings.ToLower(n), s.r.IntN(7)+1)
				}
				must(st.Exec(pid, fmt.Sprintf("SKU-%04d-%s", pid, strings.ToUpper(c.name[:3])), name, catByName[c.name], price, s.r.IntN(500), weight, desc))
				products = append(products, product{price})
			}
		}
	}

	const nOrders = 1200
	stO := s.prep(tx, "orders", "id", "user_id", "status", "created_at", "shipped_at", "shipping_country", "total")
	stI := s.prep(tx, "order_items", "order_id", "product_id", "quantity", "unit_price")
	type orderRow struct {
		user          int
		status        string
		created       time.Time
		total         float64
		items         map[int][2]float64
		country       any
		shipped       any
		shippingDelay int
	}
	for i := 1; i <= nOrders; i++ {
		o := orderRow{user: s.r.IntN(nUsers) + 1, status: s.pick(statuses), items: map[int][2]float64{}}
		o.created = randTime(userCreated[o.user], 120)
		o.country = s.pick(countries)
		if o.status == "shipped" || o.status == "delivered" {
			o.shipped = o.created.Add(time.Duration(s.r.IntN(96)+2) * time.Hour)
		}
		for n := s.r.IntN(4) + 1; n > 0; n-- {
			p := s.r.IntN(len(products))
			q := float64(s.r.IntN(3) + 1)
			o.items[p+1] = [2]float64{q, products[p].price}
		}
		for _, it := range o.items {
			o.total += it[0] * it[1]
		}
		must(stO.Exec(i, o.user, o.status, o.created, o.shipped, o.country, fmt.Sprintf("%.2f", o.total)))
		for p, it := range o.items {
			must(stI.Exec(i, p, int(it[0]), it[1]))
		}
	}

	st = s.prep(tx, "reviews", "id", "product_id", "user_id", "rating", "title", "body", "created_at")
	for i := 1; i <= 600; i++ {
		var title any = s.pick(reviewTitles)
		if s.r.IntN(8) == 0 {
			title = nil
		}
		must(st.Exec(i, s.r.IntN(len(products))+1, s.r.IntN(nUsers)+1, s.r.IntN(5)+1, title, s.pick(reviewBodies), randTime(base.AddDate(0, 3, 0), 500)))
	}

	st = s.prep(tx, "events", "id", "user_id", "session_id", "kind", "path", "payload", "ip", "user_agent", "duration_ms", "occurred_at")
	for i := 1; i <= 5000; i++ {
		var user any
		if s.r.IntN(4) > 0 {
			user = s.r.IntN(nUsers) + 1
		}
		kind := s.pick(eventKinds)
		payload := fmt.Sprintf(`{"kind": %q, "screen": {"w": %d, "h": %d}, "ref": %q}`, kind, []int{1280, 1440, 1920, 390}[s.r.IntN(4)], []int{720, 900, 1080, 844}[s.r.IntN(4)], s.pick([]string{"google", "newsletter", "direct", "twitter"}))
		var dur any
		if kind == "page_view" {
			dur = s.r.IntN(30000)
		}
		must(st.Exec(i, user, fmt.Sprintf("%08x", s.r.Uint32()), kind, s.pick(paths), payload,
			fmt.Sprintf("10.%d.%d.%d", s.r.IntN(256), s.r.IntN(256), s.r.IntN(256)), s.pick(agents), dur,
			randTime(base.AddDate(0, 6, 0), 365)))
	}

	if s.pg {
		st = s.prep(tx, "analytics.daily_signups", "day", "signups", "by_country")
		for d := 0; d < 120; d++ {
			must(st.Exec(base.AddDate(0, 0, d), s.r.IntN(40), fmt.Sprintf(`{"SE": %d, "US": %d, "DE": %d}`, s.r.IntN(10), s.r.IntN(20), s.r.IntN(8))))
		}
		st = s.prep(tx, "analytics.experiments", "name", "variants", "started_on", "config")
		for _, e := range []string{"checkout-button-color", "free-shipping-threshold", "onboarding-v2", "pricing-page-copy"} {
			must(st.Exec(e, "{control,variant_a,variant_b}", base.AddDate(0, s.r.IntN(12), 0), `{"traffic": 0.5, "owner": "growth"}`))
		}
		if _, err := tx.Exec(`REFRESH MATERIALIZED VIEW analytics.revenue_by_country`); err != nil {
			log.Fatal(err)
		}
	}
}
