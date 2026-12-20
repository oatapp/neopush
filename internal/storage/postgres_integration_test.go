//go:build integration

package storage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPostgresStoreIntegration(t *testing.T) {
	dsn := os.Getenv("NEOPUSH_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("NEOPUSH_TEST_POSTGRES_DSN not set")
	}
	ctx := t.Context()
	st, err := NewPostgresStore(ctx, dsn)
	if err != nil {
		t.Fatalf("NewPostgresStore failed: %v", err)
	}
	defer st.Close()

	// Apply migration idempotently on clean test database.
	migPath := filepath.Join("migrations", "000001_init_schema.up.sql")
	sqlBytes, err := os.ReadFile(migPath)
	if err != nil {
		t.Fatalf("read migration: %v", err)
	}
	if _, err := st.Pool().Exec(ctx, string(sqlBytes)); err != nil {
		t.Logf("migration exec note (may already be applied): %v", err)
	}

	if err := st.EnsurePartitionsAhead(ctx, 7); err != nil {
		t.Fatalf("EnsurePartitionsAhead failed: %v", err)
	}
	health, err := st.CheckDefaultPartitionsNonEmpty(ctx)
	if err != nil {
		t.Fatalf("CheckDefaultPartitionsNonEmpty failed: %v", err)
	}
	if health.InboxDefaultNonEmpty || health.LogsDefaultNonEmpty {
		t.Fatalf("unexpected non-empty default partition: %+v", health)
	}

	appID := time.Now().UnixNano()
	if _, err := st.CreateApp(ctx, App{
		AppID: appID, AppKey: "it_key_" + time.Now().Format("150405.000"), AppSecretEnc: []byte("v1:secret"), Name: "IT",
	}); err != nil {
		t.Fatalf("CreateApp failed: %v", err)
	}

	seq1, err := st.NextUserInboxSeq(ctx, appID, "u1")
	if err != nil || seq1 != 1 {
		t.Fatalf("NextUserInboxSeq = (%d, %v), want (1, nil)", seq1, err)
	}

	due := time.Now().UTC().Add(-time.Second)
	if _, err := st.CreatePushTask(ctx, PushTask{
		TaskID: appID + 1, AppID: appID, TargetType: "user",
		TargetExpr: json.RawMessage(`["u1"]`), Payload: json.RawMessage(`{"title":"it"}`),
		ScheduleAt: &due, Status: TaskPending,
	}); err != nil {
		t.Fatalf("CreatePushTask failed: %v", err)
	}
	claimed, err := st.ClaimDueScheduledTasks(ctx, time.Now().UTC(), 10)
	if err != nil || len(claimed) == 0 {
		t.Fatalf("ClaimDueScheduledTasks = (%d, %v)", len(claimed), err)
	}
}
