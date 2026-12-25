// Package store is Forest's persistence layer. It speaks one portable SQL
// subset so the same code runs on embedded SQLite (single container) and on
// PostgreSQL (several replicas).
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrations embed.FS

// ErrNotFound is returned when a single-row lookup finds nothing.
var ErrNotFound = errors.New("not found")

type Store struct {
	db       *sql.DB
	postgres bool

	// Seal and Open, when set, encrypt policy specs at rest. Specs can carry
	// Wi-Fi passwords and custom payloads with credentials in them.
	Seal func(plain []byte) string
	Open func(sealed string) ([]byte, error)
}

// Open connects to the database named by dsn and applies pending migrations.
// dsn is either postgres://... or sqlite:<path> (or a bare file path).
func Open(ctx context.Context, dsn string) (*Store, error) {
	s := &Store{}
	var err error
	switch {
	case strings.HasPrefix(dsn, "postgres://"), strings.HasPrefix(dsn, "postgresql://"):
		s.postgres = true
		if s.db, err = sql.Open("pgx", dsn); err != nil {
			return nil, err
		}
		s.db.SetMaxOpenConns(20)
	default:
		path := strings.TrimPrefix(strings.TrimPrefix(dsn, "sqlite://"), "sqlite:")
		if path == "" {
			return nil, errors.New("empty database path")
		}
		if path != ":memory:" {
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				return nil, err
			}
		}
		q := url.Values{}
		// busy_timeout first, so the other pragmas wait for a lock instead of failing.
		q.Add("_pragma", "busy_timeout(10000)")
		q.Add("_pragma", "journal_mode(WAL)")
		q.Add("_pragma", "foreign_keys(1)")
		q.Add("_pragma", "synchronous(NORMAL)")
		// Large sorts and GROUP BYs spill to a temporary file by default. The
		// container image has no temporary directory and a read-only root, so
		// keep them in memory.
		q.Add("_pragma", "temp_store(MEMORY)")
		q.Set("_txlock", "immediate")
		if s.db, err = sql.Open("sqlite", "file:"+path+"?"+q.Encode()); err != nil {
			return nil, err
		}
		if path == ":memory:" {
			s.db.SetMaxOpenConns(1)
		} else {
			s.db.SetMaxOpenConns(8)
		}
	}
	// Switching a new SQLite file to WAL needs the file to itself for a moment
	// and does not wait for a lock, so a second process opening it at the same
	// instant is told "busy". Trying again is all it takes.
	for wait := 20 * time.Millisecond; ; wait *= 2 {
		err = s.db.PingContext(ctx)
		if err == nil || s.postgres || wait > 3*time.Second || !strings.Contains(err.Error(), "SQLITE_BUSY") {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
	}
	if err != nil {
		s.db.Close()
		return nil, fmt.Errorf("database: %w", err)
	}
	if err := s.migrate(ctx); err != nil {
		s.db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return s, nil
}

func (s *Store) Close() error                   { return s.db.Close() }
func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }
func (s *Store) Postgres() bool                 { return s.postgres }

// Driver names the database in use, for the health page.
func (s *Store) Driver() string {
	if s.postgres {
		return "postgres"
	}
	return "sqlite"
}

// migrate applies pending migrations. Several processes may start against
// one database at the same moment (replicas of a deployment), so each step
// runs in a transaction only one of them can be in: an advisory lock on
// PostgreSQL, the write lock of an immediate transaction on SQLite. Whoever
// comes second finds the migration recorded and skips it.
func (s *Store) migrate(ctx context.Context) error {
	locked := func(fn func(tx *Tx) error) error {
		return s.Tx(ctx, func(tx *Tx) error {
			if s.postgres {
				if _, err := tx.tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(7203366115)`); err != nil {
					return err
				}
			}
			return fn(tx)
		})
	}
	err := locked(func(tx *Tx) error {
		_, err := tx.tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (name TEXT PRIMARY KEY, applied_at BIGINT NOT NULL)`)
		return err
	})
	if err != nil {
		return err
	}
	names, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	sort.Strings(names)
	for _, name := range names {
		base := filepath.Base(name)
		body, err := migrations.ReadFile(name)
		if err != nil {
			return err
		}
		sqlText := string(body)
		if s.postgres {
			sqlText = strings.ReplaceAll(sqlText, " BLOB", " BYTEA")
		}
		err = locked(func(tx *Tx) error {
			var n int
			if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM schema_migrations WHERE name = ?`, base).Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				return nil
			}
			for _, stmt := range splitStatements(sqlText) {
				if _, err := tx.tx.ExecContext(ctx, stmt); err != nil {
					return fmt.Errorf("%s: %w\n%s", base, err, stmt)
				}
			}
			_, err := tx.Exec(ctx, `INSERT INTO schema_migrations (name, applied_at) VALUES (?, ?)`, base, nowMillis())
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// splitStatements splits a migration file on semicolons, dropping comment lines.
func splitStatements(text string) []string {
	var lines []string
	for _, l := range strings.Split(text, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(l), "--") {
			lines = append(lines, l)
		}
	}
	var out []string
	for _, st := range strings.Split(strings.Join(lines, "\n"), ";") {
		if st = strings.TrimSpace(st); st != "" {
			out = append(out, st)
		}
	}
	return out
}

// rebind turns ? placeholders into $1, $2 ... for PostgreSQL.
func (s *Store) rebind(q string) string {
	if !s.postgres || !strings.Contains(q, "?") {
		return q
	}
	var b strings.Builder
	n := 0
	for i := 0; i < len(q); i++ {
		if q[i] == '?' {
			n++
			b.WriteByte('$')
			b.WriteString(strconv.Itoa(n))
		} else {
			b.WriteByte(q[i])
		}
	}
	return b.String()
}

// querier is satisfied by both *sql.DB and *sql.Tx.
type querier interface {
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
}

// Q is the query surface shared by Store and Tx. Queries are written with ?
// placeholders in the portable subset described in the first migration.
type Q interface {
	Exec(ctx context.Context, q string, args ...any) (int64, error)
	Query(ctx context.Context, q string, args ...any) (*sql.Rows, error)
	QueryRow(ctx context.Context, q string, args ...any) *sql.Row
}

func (s *Store) Exec(ctx context.Context, q string, args ...any) (int64, error) {
	return exec(ctx, s.connection(ctx), s.rebind(q), cleanArgs(args))
}
func (s *Store) Query(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	return s.connection(ctx).QueryContext(ctx, s.rebind(q), cleanArgs(args)...)
}
func (s *Store) QueryRow(ctx context.Context, q string, args ...any) *sql.Row {
	return s.connection(ctx).QueryRowContext(ctx, s.rebind(q), cleanArgs(args)...)
}

// cleanArgs drops what PostgreSQL refuses in text: NUL bytes and invalid
// UTF-8. SQLite would store them, and text a device reports (a package name,
// the error of a script) can hold either, so without this a report could fail
// on one database for its content alone, every time it is sent again. Doing
// it here, where every statement passes, keeps the two databases storing the
// same thing. Binary values are passed as []byte and are left alone.
func cleanArgs(args []any) []any {
	var out []any
	for i, a := range args {
		s, ok := a.(string)
		if !ok {
			if v := reflect.ValueOf(a); v.IsValid() && v.Kind() == reflect.String {
				s, ok = v.String(), true
			}
		}
		if !ok || (strings.IndexByte(s, 0) < 0 && utf8.ValidString(s)) {
			continue
		}
		if out == nil {
			out = append([]any(nil), args...)
		}
		out[i] = strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "")
	}
	if out == nil {
		return args
	}
	return out
}

// Tx is a transaction with the same query surface as Store.
type Tx struct {
	s     *Store
	tx    *sql.Tx
	depth int // nested Tx calls in progress, for savepoint names
}

func (t *Tx) Exec(ctx context.Context, q string, args ...any) (int64, error) {
	return exec(ctx, t.tx, t.s.rebind(q), cleanArgs(args))
}
func (t *Tx) Query(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	return t.tx.QueryContext(ctx, t.s.rebind(q), cleanArgs(args)...)
}
func (t *Tx) QueryRow(ctx context.Context, q string, args ...any) *sql.Row {
	return t.tx.QueryRowContext(ctx, t.s.rebind(q), cleanArgs(args)...)
}

func exec(ctx context.Context, q querier, query string, args []any) (int64, error) {
	res, err := q.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

type transactionKey struct{ store *Store }

func (s *Store) connection(ctx context.Context) querier {
	if tx, ok := ctx.Value(transactionKey{s}).(*Tx); ok {
		return tx.tx
	}
	return s.db
}

// WithKVLock runs a read-modify-write sequence exclusively across replicas.
// The transient row's unique key serializes writers until commit. All Store
// calls using the supplied context join the transaction, including nested Tx
// calls. Do not retain the context, start goroutines or do network I/O in fn.
func (s *Store) WithKVLock(ctx context.Context, bucket, key string, fn func(context.Context) error) error {
	return s.Tx(ctx, func(tx *Tx) error {
		ctx = context.WithValue(ctx, transactionKey{s}, tx)
		if s.postgres {
			// A holder that never finishes must not make every later caller
			// wait forever: give up on the lock row after a while instead.
			if _, err := tx.tx.ExecContext(ctx, "SET LOCAL lock_timeout = '15s'"); err != nil {
				return err
			}
		}
		lockBucket := "lock." + bucket
		if err := s.KVSet(ctx, lockBucket, key, nil); err != nil {
			return err
		}
		if err := fn(ctx); err != nil {
			return err
		}
		return s.KVDelete(ctx, lockBucket, key)
	})
}

// Tx runs fn in a transaction, committing if it returns nil.
func (s *Store) Tx(ctx context.Context, fn func(tx *Tx) error) error {
	if current, ok := ctx.Value(transactionKey{s}).(*Tx); ok {
		return current.nested(ctx, fn)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if s.postgres {
		// If this process dies mid-transaction, a pooler such as PgBouncer can
		// keep the server connection, and with it the transaction and its row
		// locks, open indefinitely. Have the server end it instead.
		if _, err := tx.ExecContext(ctx, "SET LOCAL idle_in_transaction_session_timeout = '60s'"); err != nil {
			return err
		}
	}
	if err := fn(&Tx{s: s, tx: tx}); err != nil {
		return err
	}
	return tx.Commit()
}

// Isolate runs a best-effort step. Inside a transaction (ctx carries one, see
// WithKVLock) the step gets a savepoint, so its failure leaves the
// transaction usable; outside one it simply runs. Use it for work whose
// failure the caller logs and carries on from.
func (s *Store) Isolate(ctx context.Context, fn func() error) error {
	if current, ok := ctx.Value(transactionKey{s}).(*Tx); ok {
		return current.nested(ctx, func(*Tx) error { return fn() })
	}
	return fn()
}

// nested runs fn inside a savepoint of the surrounding transaction. If fn
// fails, only its own work is undone and the surrounding transaction stays
// usable. Without the savepoint PostgreSQL would refuse every later statement
// of the transaction after one failed, while SQLite would carry on, and code
// that handles an expected failure (a lost enrollment race) would behave
// differently on the two.
func (t *Tx) nested(ctx context.Context, fn func(tx *Tx) error) error {
	t.depth++
	defer func() { t.depth-- }()
	name := fmt.Sprintf("forest_sp_%d", t.depth)
	if _, err := t.tx.ExecContext(ctx, "SAVEPOINT "+name); err != nil {
		return err
	}
	if err := fn(t); err != nil {
		if _, rerr := t.tx.ExecContext(ctx, "ROLLBACK TO SAVEPOINT "+name); rerr != nil {
			return errors.Join(err, rerr)
		}
		_, _ = t.tx.ExecContext(ctx, "RELEASE SAVEPOINT "+name)
		return err
	}
	_, err := t.tx.ExecContext(ctx, "RELEASE SAVEPOINT "+name)
	return err
}

// collect scans every row with scan and closes rows.
func collect[T any](rows *sql.Rows, err error, scan func(sc scanner) (T, error)) ([]T, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

type scanner interface{ Scan(dest ...any) error }

func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// placeholders returns "?, ?, ?" for n arguments.
func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.Repeat("?, ", n-1) + "?"
}

func anySlice[T any](in []T) []any {
	out := make([]any, len(in))
	for i, v := range in {
		out[i] = v
	}
	return out
}

// like escapes a user string for a case-insensitive contains match.
func like(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + strings.ToLower(r.Replace(s)) + "%"
}

// ---- key/value ----

// KVGet returns the value stored under bucket/key, or ErrNotFound.
func (s *Store) KVGet(ctx context.Context, bucket, key string) ([]byte, error) {
	var v []byte
	err := s.QueryRow(ctx, `SELECT value FROM kv WHERE bucket = ? AND key = ?`, bucket, key).Scan(&v)
	return v, notFound(err)
}

func (s *Store) KVSet(ctx context.Context, bucket, key string, value []byte) error {
	if value == nil {
		value = []byte{}
	}
	_, err := s.Exec(ctx, `INSERT INTO kv (bucket, key, value) VALUES (?, ?, ?)
		ON CONFLICT (bucket, key) DO UPDATE SET value = excluded.value`, bucket, key, value)
	return err
}

func (s *Store) KVDelete(ctx context.Context, bucket, key string) error {
	_, err := s.Exec(ctx, `DELETE FROM kv WHERE bucket = ? AND key = ?`, bucket, key)
	return err
}

// KVKeys lists the keys in a bucket that start with prefix, sorted.
func (s *Store) KVKeys(ctx context.Context, bucket, prefix string) ([]string, error) {
	rows, err := s.Query(ctx, `SELECT key FROM kv WHERE bucket = ? ORDER BY key`, bucket)
	keys, err := collect(rows, err, func(sc scanner) (string, error) {
		var k string
		return k, sc.Scan(&k)
	})
	if err != nil || prefix == "" {
		return keys, err
	}
	out := keys[:0]
	for _, k := range keys {
		if strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}
	return out, nil
}
