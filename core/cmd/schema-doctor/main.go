// schema-doctor: migration safety lint and live PostgreSQL schema drift check.
//
//	go run ./cmd/schema-doctor -lint [-strict] [-dir ../migrations]
//	LAIAI_DSN="postgres://user:pass@host:5432/laiai?sslmode=disable" go run ./cmd/schema-doctor [-dir ../migrations]
package main

import (
	"context"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/laiai/laiai-next/core/internal/dbopen"
	"github.com/laiai/laiai-next/core/internal/migrate"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func main() {
	dir := flag.String("dir", "../migrations", "migrations directory")
	lintOnly := flag.Bool("lint", false, "run offline migration lint only")
	strict := flag.Bool("strict", false, "fail on warnings as well as danger")
	readOnly := flag.Bool("read-only", false, "require a matching PostgreSQL schema without initializing migration history")
	flag.Parse()
	if *readOnly && *lintOnly {
		fmt.Fprintln(os.Stderr, "use -read-only separately from -lint")
		os.Exit(2)
	}

	fsys := os.DirFS(*dir)

	findings, err := migrate.Lint(fsys)
	if err != nil {
		fmt.Fprintf(os.Stderr, "lint: %v\n", err)
		os.Exit(2)
	}
	for _, f := range findings {
		fmt.Println(f.String())
	}
	lintFail := migrate.HasDanger(findings) || (*strict && len(findings) > 0)
	if *lintOnly {
		if lintFail {
			fmt.Fprintln(os.Stderr, "FAIL: migration lint")
			os.Exit(1)
		}
		fmt.Println("OK: migration lint clean")
		return
	}
	if migrate.HasDanger(findings) {
		fmt.Fprintln(os.Stderr, "FAIL: destructive DDL present (run with -lint for detail)")
		os.Exit(1)
	}

	dsn := os.Getenv("LAIAI_DSN")
	if dsn == "" {
		fmt.Fprintln(os.Stderr, "LAIAI_DSN required for drift check (or pass -lint for offline only)")
		os.Exit(2)
	}
	if *readOnly && dbopen.IsSQLiteDSN(dsn) {
		fmt.Fprintln(os.Stderr, "-read-only requires PostgreSQL")
		os.Exit(2)
	}
	db, err := dbopen.Open(dsn, &gorm.Config{DisableAutomaticPing: *readOnly, Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		fmt.Fprintln(os.Stderr, "database connection failed")
		os.Exit(2)
	}

	if *readOnly {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		err := migrate.VerifyPGHead(ctx, db, fsys)
		cancel()
		if err != nil {
			fmt.Fprintln(os.Stderr, "FAIL: read-only schema check rejected the target; verify migration history and required tables")
			os.Exit(1)
		}
		fmt.Println("OK: read-only PostgreSQL schema check passed")
		return
	}
	problems := 0

	applied, pending, err := migrate.Status(db, fsys)
	if err != nil {
		fmt.Fprintf(os.Stderr, "status: %v\n", err)
		os.Exit(2)
	}
	if len(pending) > 0 {
		fmt.Printf("DRIFT: %d pending migration(s) not applied: %v\n", len(pending), pending)
		problems++
	}

	known := map[string]bool{}
	if files, gerr := fs.Glob(fsys, "*.sql"); gerr == nil {
		for _, f := range files {
			known[strings.TrimSuffix(f, ".sql")] = true
		}
	}
	for _, v := range applied {
		if !known[v] {
			fmt.Printf("DRIFT: applied version %q not present in repo migrations (history divergence?)\n", v)
			problems++
		}
	}

	tables, err := migrate.CreatedTables(fsys)
	if err != nil {
		fmt.Fprintf(os.Stderr, "createdtables: %v\n", err)
		os.Exit(2)
	}
	for _, tbl := range tables {
		if !db.Migrator().HasTable(tbl) {
			fmt.Printf("DRIFT: expected table %q missing from live schema\n", tbl)
			problems++
		}
	}

	if problems > 0 {
		fmt.Fprintf(os.Stderr, "FAIL: %d schema drift problem(s)\n", problems)
		os.Exit(1)
	}
	fmt.Printf("OK: schema at head (%d applied, %d tables verified), no drift\n", len(applied), len(tables))
}
