// Package testdb allocates a private database for each test harness.
package testdb

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// URL returns a temporary SQLite file or a new schema in the PostgreSQL test database.
// Give every connection in the pool the same private search path. Never
// migrate the caller's default schema, even when tests run concurrently.
func URL(t testing.TB) string {
	t.Helper()
	dsn := os.Getenv("FOREST_TEST_DATABASE_URL")
	if dsn == "" {
		return "sqlite:" + filepath.Join(t.TempDir(), "forest.db")
	}
	u, err := url.Parse(dsn)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		t.Fatal("FOREST_TEST_DATABASE_URL must be a PostgreSQL URL")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	var id [12]byte
	rand.Read(id[:])
	schema := "forest_test_" + hex.EncodeToString(id[:])
	if _, err := db.ExecContext(t.Context(), "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := db.Exec("DROP SCHEMA " + schema + " CASCADE"); err != nil {
			t.Error(err)
		}
	})
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return u.String()
}
