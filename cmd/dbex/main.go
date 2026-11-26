// Command dbex is a terminal UI for exploring databases.
//
//	dbex postgres://user:pass@localhost:5432/mydb
//	dbex ./data.sqlite
//	dbex mysql://user:pass@localhost:3306/mydb
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/antonholscher/dbex/internal/db"
	"github.com/antonholscher/dbex/internal/ui"
	tea "github.com/charmbracelet/bubbletea"
)

var version = "dev"

const usage = `dbex — explore your database from the terminal

Usage:
  dbex <connection-string>

Examples:
  dbex postgres://user:pass@localhost:5432/shop
  dbex "host=localhost dbname=shop user=me"
  dbex ./playground/shop.db
  dbex sqlite://path/to/file.sqlite
  dbex mysql://user:pass@localhost:3306/shop

The connection string can also be given via the DBEX_URL or DATABASE_URL
environment variables.
`

func main() {
	var dsn string
	switch {
	case len(os.Args) > 1 && (os.Args[1] == "-h" || os.Args[1] == "--help"):
		fmt.Print(usage)
		return
	case len(os.Args) > 1 && (os.Args[1] == "-v" || os.Args[1] == "--version"):
		fmt.Println("dbex", version)
		return
	case len(os.Args) > 1:
		dsn = os.Args[1]
	case os.Getenv("DBEX_URL") != "":
		dsn = os.Getenv("DBEX_URL")
	case os.Getenv("DATABASE_URL") != "":
		dsn = os.Getenv("DATABASE_URL")
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}

	conn, err := db.Open(context.Background(), dsn)
	if err != nil {
		fmt.Fprintln(os.Stderr, "dbex:", err)
		os.Exit(1)
	}
	defer conn.Close()

	p := tea.NewProgram(ui.New(conn), tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "dbex:", err)
		os.Exit(1)
	}
}
