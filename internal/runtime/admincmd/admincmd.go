// Package admincmd implements the `admin create-user` CLI command shared by
// the standalone admin binary and the all-in-one neopush binary.
package admincmd

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/oatapp/neopush/internal/authn"
	"github.com/oatapp/neopush/internal/config"
	"github.com/oatapp/neopush/internal/storage"
	"github.com/oatapp/neopush/pkg/snowflake"
)

// RunCreateUser executes `create-user [--config=<path>] --username=<name> --password=<pass> [--email=<email>]`.
func RunCreateUser(args []string) {
	fs := flag.NewFlagSet("create-user", flag.ExitOnError)
	configFlag := fs.String("config", "", "path to TOML configuration file (overrides NEOPUSH_CONFIG)")
	username := fs.String("username", "", "admin username")
	password := fs.String("password", "", "admin password (min 10 chars)")
	email := fs.String("email", "", "optional admin email")
	_ = fs.Parse(args)

	if *username == "" || *password == "" {
		fmt.Fprintln(os.Stderr, "error: --username and --password are required")
		os.Exit(2)
	}
	configVisited := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "config" {
			configVisited = true
		}
	})
	configPath := strings.TrimSpace(os.Getenv("NEOPUSH_CONFIG"))
	if configVisited {
		configPath = strings.TrimSpace(*configFlag)
	}
	dsn, err := config.LoadPostgresDSN(configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "load config failed: %v\n", err)
		os.Exit(1)
	}
	if dsn == "" {
		fmt.Fprintln(os.Stderr, "error: postgres.host/database (NEOPUSH_POSTGRES_HOST/NEOPUSH_POSTGRES_DATABASE) or postgres.dsn (NEOPUSH_POSTGRES_DSN) is required")
		os.Exit(1)
	}
	hash, err := authn.HashPassword(*password)
	if err != nil {
		fmt.Fprintf(os.Stderr, "hash password failed: %v\n", err)
		os.Exit(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pgStore, err := storage.NewPostgresStore(ctx, dsn)
	if err != nil {
		fmt.Fprintf(os.Stderr, "connect postgres failed: %v\n", err)
		os.Exit(1)
	}
	defer pgStore.Close()

	idGen, _ := snowflake.New(1)
	u, err := pgStore.CreateAdminUser(ctx, storage.AdminUser{
		AdminID:      idGen.NextID(),
		Username:     *username,
		Email:        *email,
		PasswordHash: hash,
		Status:       1,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "create admin user failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("created admin user id=%d username=%s\n", u.AdminID, u.Username)
}
