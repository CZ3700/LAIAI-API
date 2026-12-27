// migrate command applies versioned SQL migrations under migrations/ to PostgreSQL (or SQLite).
//
//	LAIAI_DSN="postgres://user:pass@host:5432/laiai?sslmode=disable" go run ./cmd/migrate [-dir ../migrations] [-status]
package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/laiai/laiai-next/core/internal/dbopen"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/laiai/laiai-next/core/internal/migrate"
	"github.com/laiai/laiai-next/core/internal/server"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func main() {
	dir := flag.String("dir", "../migrations", "migrations directory")
	statusOnly := flag.Bool("status", false, "show applied/pending and exit")
	routing := flag.Bool("routing-backfill", false, "after SQL migrations explicitly populate legacy routing and missing presets offline")
	parts := flag.Bool("attempt-partitions", false, "maintain daily PG attempt partitions and expire data older than 30 UTC days, without applying schema migrations")
	flag.Parse()

	dsn := os.Getenv("LAIAI_DSN")
	if dsn == "" {
		fmt.Fprintln(os.Stderr, "LAIAI_DSN required (refusing to guess a database)")
		os.Exit(1)
	}
	db, err := dbopen.Open(dsn, &gorm.Config{Logger: logger.Default.LogMode(logger.Warn)})
	if err != nil {
		fmt.Fprintf(os.Stderr, "connect: %v\n", err)
		os.Exit(1)
	}
	fsys := os.DirFS(*dir)

	if *statusOnly {
		applied, pending, err := migrate.Status(db, fsys)
		if err != nil {
			fmt.Fprintf(os.Stderr, "status: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("applied (%d): %v\npending (%d): %v\n", len(applied), applied, len(pending), pending)
		return
	}

	if *parts {
		if *routing || db.Dialector.Name() != "postgres" {
			fmt.Fprintln(os.Stderr, "attempt maintenance requires PostgreSQL and a separate invocation")
			os.Exit(2)
		}
		if err := invocation.MaintainAttempts(context.Background(), db); err != nil {
			fmt.Fprintf(os.Stderr, "attempt partitions failed: %v\n", err)
			os.Exit(2)
		}
		fmt.Println("attempt partitions ready")
		return
	}
	ran, err := migrate.Up(db, fsys)
	for _, v := range ran {
		fmt.Println("applied:", v)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "migrate failed: %v\n", err)
		os.Exit(2)
	}
	if len(ran) == 0 {
		fmt.Println("up to date")
	}
	if *routing {
		if err := server.RunRoutingMaintenance(context.Background(), db); err != nil {
			fmt.Fprintf(os.Stderr, "routing backfill failed: %v\n", err)
			os.Exit(2)
		}
		fmt.Println("routing backfill complete")
	}
}
