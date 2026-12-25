package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// applied lists every migration that has been committed, with the SHA-256 of
// its content. A migration that has run somewhere must never change: a
// database that already applied it would silently miss the edit. To change
// the schema, add a new file and add its hash here.
var applied = map[string]string{
	"0001_init.sql":                 "2a0cdc18569f43a8645a3f5ecbc26cbcaf3639c567eb5ea12d514183a8709d21",
	"0002_token_device.sql":         "7d9f7acd6d82fcc0a8518b681a7876cb64fa644e2a16c6705b141db59bfb497f",
	"0003_one_link_per_channel.sql": "e0f393ff5ad61842b0288312103250f7b0c0e230273071366d009bc277788de5",
}

func TestMigrationsAreNeverEdited(t *testing.T) {
	names, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil || len(names) == 0 {
		t.Fatalf("no migrations: %v", err)
	}
	seen := map[string]bool{}
	for _, name := range names {
		body, _ := migrations.ReadFile(name)
		sum := sha256.Sum256(body)
		base := filepath.Base(name)
		seen[base] = true
		want, ok := applied[base]
		if !ok {
			t.Errorf("%s is new: add it to the list in this test with hash %s", base, hex.EncodeToString(sum[:]))
		} else if got := hex.EncodeToString(sum[:]); got != want {
			t.Errorf("%s was edited after it was committed. Restore it and put the change in a new migration.", base)
		}
	}
	for base := range applied {
		if !seen[base] {
			t.Errorf("%s was removed; migrations are never deleted", base)
		}
	}
}

func openTest(t *testing.T) *Store {
	t.Helper()
	dsn := "sqlite:" + filepath.Join(t.TempDir(), "forest.db")
	if pg := os.Getenv("FOREST_TEST_DATABASE_URL"); pg != "" {
		dsn = pg
	}
	s, err := Open(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// The index migration must cope with a database that holds two links of one
// device on one channel, and the index must then refuse a new duplicate.
func TestOneLinkPerChannelMigration(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	body, err := migrations.ReadFile("migrations/0003_one_link_per_channel.sql")
	if err != nil {
		t.Fatal(err)
	}
	stmts := splitStatements(string(body))
	run := func(q string, args ...any) {
		t.Helper()
		if _, err := s.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}
	run(`DROP INDEX device_channels_one_per_channel`)
	run(`INSERT INTO devices (id, name, platform, status, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`, "dev-1", "one", "linux", "enrolled", 1, 1)
	link := `INSERT INTO device_channels (channel, external_id, device_id, state, enrolled_at) VALUES (?, ?, ?, '{}', ?)`
	run(link, "agent", "old", "dev-1", 100)
	run(link, "agent", "new", "dev-1", 200)
	run(link, "agent", "tie-a", "dev-1", 200)
	run(link, "native", "other-channel", "dev-1", 50)
	for _, stmt := range stmts {
		run(stmt)
	}
	rows, err := s.Query(ctx, `SELECT channel, external_id FROM device_channels WHERE device_id = ? ORDER BY channel`, "dev-1")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		var c, e string
		_ = rows.Scan(&c, &e)
		got = append(got, c+"/"+e)
	}
	rows.Close()
	if len(got) != 2 || got[0] != "agent/tie-a" || got[1] != "native/other-channel" {
		t.Fatalf("want the newest agent link and the native link, got %v", got)
	}
	if _, err := s.Exec(ctx, link, "agent", "again", "dev-1", 300); err == nil {
		t.Fatal("the index should refuse a second link on one channel")
	}
}

// Replicas that start together against an empty database must all come up.
func TestConcurrentMigration(t *testing.T) {
	ctx := context.Background()
	dsn := "sqlite:" + filepath.Join(t.TempDir(), "forest.db")
	if pg := os.Getenv("FOREST_TEST_DATABASE_URL"); pg != "" {
		// A fresh schema, so the database starts empty for this test.
		admin, err := sql.Open("pgx", pg)
		if err != nil {
			t.Fatal(err)
		}
		defer admin.Close()
		schema := fmt.Sprintf("migrate_%d", time.Now().UnixNano())
		if _, err := admin.ExecContext(ctx, `CREATE SCHEMA `+schema); err != nil {
			t.Fatal(err)
		}
		defer admin.ExecContext(ctx, `DROP SCHEMA `+schema+` CASCADE`)
		sep := "?"
		if strings.Contains(pg, "?") {
			sep = "&"
		}
		dsn = pg + sep + "search_path=" + schema
	}
	errs := make(chan error, 6)
	for i := 0; i < cap(errs); i++ {
		go func() {
			s, err := Open(ctx, dsn)
			if err == nil {
				err = s.Close()
			}
			errs <- err
		}()
	}
	for i := 0; i < cap(errs); i++ {
		if err := <-errs; err != nil {
			t.Errorf("a replica failed to start: %v", err)
		}
	}
	s, err := Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var n int
	if err := s.QueryRow(ctx, `SELECT COUNT(*) FROM schema_migrations`).Scan(&n); err != nil || n != len(applied) {
		t.Fatalf("want %d migrations recorded once each, got %d (%v)", len(applied), n, err)
	}
}
