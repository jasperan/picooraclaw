package oracle

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// recordingConnector accepts every statement and remembers it, so a migration can be replayed
// without a database.
type recordingConnector struct {
	mu    sync.Mutex
	stmts []string
}

func (c *recordingConnector) Connect(context.Context) (driver.Conn, error) {
	return &recordingConn{c}, nil
}
func (c *recordingConnector) Driver() driver.Driver { return nil }

func (c *recordingConnector) record(q string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stmts = append(c.stmts, q)
}

type recordingConn struct{ rc *recordingConnector }

func (c *recordingConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("unsupported") }
func (c *recordingConn) Close() error                        { return nil }
func (c *recordingConn) Begin() (driver.Tx, error)           { return nil, errors.New("unsupported") }

func (c *recordingConn) ExecContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Result, error) {
	c.rc.record(q)
	return driver.RowsAffected(0), nil
}

type noRows struct{}

func (noRows) Columns() []string         { return []string{"meta_value"} }
func (noRows) Close() error              { return nil }
func (noRows) Next([]driver.Value) error { return errors.New("EOF") }

func (c *recordingConn) QueryContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Rows, error) {
	c.rc.record(q)
	return noRows{}, nil
}

// additiveStatement matches the only statements a migration may run: new objects, new columns and
// bookkeeping rows in PICO_META.
var additiveStatement = regexp.MustCompile(`(?is)^\s*(` +
	`CREATE\s+(UNIQUE\s+|VECTOR\s+|JSON\s+RELATIONAL\s+DUALITY\s+)?(TABLE|INDEX|VIEW|PROPERTY\s+GRAPH)\s` +
	`|ALTER\s+TABLE\s+\w+\s+ADD\s` +
	`|MERGE\s+INTO\s+PICO_META\s` +
	`)`)

// Migrations only ever add: versions strictly increase, and no step drops, renames, rewrites or
// deletes anything an earlier version created. An applied step is never edited; a new one is appended.
func TestMigrationsAreOrderedAndAdditive(t *testing.T) {
	if len(migrations) == 0 {
		t.Fatal("no migrations registered")
	}
	prev := "0.0.0"
	for _, m := range migrations {
		if compareVersions(m.Version, prev) <= 0 {
			t.Errorf("migration %s must have a higher version than the one before it (%s)", m.Version, prev)
		}
		prev = m.Version

		rec := &recordingConnector{}
		db := sql.OpenDB(rec)
		if err := m.Apply(db); err != nil {
			t.Errorf("migration %s: Apply returned %v", m.Version, err)
		}
		_ = db.Close()

		if len(rec.stmts) == 0 {
			t.Errorf("migration %s ran no statements", m.Version)
		}
		for _, stmt := range rec.stmts {
			if !additiveStatement.MatchString(stmt) {
				first, _, _ := strings.Cut(strings.TrimSpace(stmt), "\n")
				t.Errorf("migration %s runs a non-additive statement: %s", m.Version, first)
			}
		}
	}
}
