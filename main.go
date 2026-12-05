package main

import (
	"database/sql"
	"embed"
	"flag"
	"fmt"
	"log"
	"os"

	_ "modernc.org/sqlite"

	"github.com/vincent/musictwin/pkg"
)

//go:embed static
var staticFiles embed.FS

var (
	dbfile = flag.String("database", "/data/musictwin.sqlite", "SQLite database file path")
	addr   = flag.String("addr", ":7331", "HTTP listen address")
)

func touch(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	return f.Close()
}

func main() {
	flag.Parse()

	if err := touch(*dbfile); err != nil {
		log.Fatalf("database %q is not writable: %v", *dbfile, err)
	}

	db, err := sql.Open("sqlite", *dbfile)
	if err != nil {
		log.Fatalf("open db: %v", err)
	}
	defer db.Close()

	store, err := pkg.NewStore(db)
	if err != nil {
		log.Fatalf("store init: %v", err)
	}

	homeHTML, err := staticFiles.ReadFile("static/index.html")
	if err != nil {
		log.Fatalf("read embedded index.html: %v", err)
	}

	srv, err := pkg.NewServer(store, homeHTML)
	if err != nil {
		log.Fatalf("server init: %v", err)
	}

	fmt.Printf("musictwin v0.1.0\n")
	if err := srv.Listen(*addr); err != nil {
		log.Fatalf("server: %v", err)
	}
}
