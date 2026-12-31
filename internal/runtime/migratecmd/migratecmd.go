// Package migratecmd implements the minimal `migrate up|status` CLI command
// shared by the standalone migrate binary and the all-in-one neopush binary.
package migratecmd

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/oatapp/neopush/internal/config"
	"github.com/oatapp/neopush/internal/runtime/cli"
	"github.com/oatapp/neopush/internal/storage"
)

// Run executes `migrate [--config=<path>] <up|status>` and exits the process on error.
func Run(args []string) {
	action, configPath, err := cli.ParseMigrateArgs(args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		fmt.Fprintf(os.Stderr, "error: %v\nusage: migrate [--config=<path>] <up|status>\n", err)
		os.Exit(2)
	}
	dsn, err := config.LoadPostgresDSN(configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "load config failed: %v\n", err)
		os.Exit(1)
	}
	if dsn == "" {
		fmt.Fprintln(os.Stderr, "error: postgres.host/database (NEOPUSH_POSTGRES_HOST/NEOPUSH_POSTGRES_DATABASE) or postgres.dsn (NEOPUSH_POSTGRES_DSN) is required for migrate")
		os.Exit(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	pgStore, err := storage.NewPostgresStore(ctx, dsn)
	if err != nil {
		fmt.Fprintf(os.Stderr, "connect postgres failed: %v\n", err)
		os.Exit(1)
	}
	defer pgStore.Close()

	switch action {
	case "up":
		n, err := storage.MigrateUp(ctx, pgStore.Pool())
		if err != nil {
			fmt.Fprintf(os.Stderr, "migrate up failed: %v\n", err)
			os.Exit(1)
		}
		ver, _ := storage.SchemaVersion(ctx, pgStore.Pool())
		fmt.Printf("migrations applied=%d current_version=%d\n", n, ver)
	case "status":
		got, err := storage.SchemaVersion(ctx, pgStore.Pool())
		if err != nil {
			fmt.Fprintf(os.Stderr, "migrate status failed: %v\n", err)
			os.Exit(1)
		}
		want, _ := storage.ExpectedSchemaVersion()
		fmt.Printf("current_version=%d expected_version=%d\n", got, want)
		if got < want {
			os.Exit(1)
		}
	default:
		fmt.Fprintf(os.Stderr, "unknown migrate action %q (want up|status)\n", action)
		os.Exit(2)
	}
}
