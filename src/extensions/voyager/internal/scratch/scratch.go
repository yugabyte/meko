// Package scratch manages throwaway databases used to test candidate translations. The server they
// live on is the sandbox: a throwaway branch of the fleet's target cluster (internal/sandbox),
// so nothing is ever created on the real target. The test runs of a fleet share that branch, and
// Create drops any database of the name it is given: what keeps one run from dropping another's
// is the name, which the test stage builds from the migration's own database name
// (stages.scratchDBName), unique in the fleet.
package scratch

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"net/url"

	"github.com/jackc/pgx/v5"
)

// WithDB returns dsn pointed at another database on the same server. It fails rather than return
// the DSN unchanged: a connection silently left on the original database is the worst outcome (a
// password with an unescaped '#' once made every target write land in the postgres database).
func WithDB(dsn, db string) (string, error) {
	u, err := url.Parse(dsn)
	if err != nil {
		return "", fmt.Errorf("DSN is not a valid URL (percent-encode special characters in the password): %w", err)
	}
	if u.Scheme != "postgres" && u.Scheme != "postgresql" || u.Host == "" || u.Fragment != "" {
		return "", fmt.Errorf("DSN must be postgres://user:password@host:port/db with special characters percent-encoded")
	}
	u.Path = "/" + db
	return u.String(), nil
}

type DB struct {
	Name  string
	Conn  *pgx.Conn
	admin string
}

var unsafe = regexp.MustCompile(`[^a-z0-9_]+`)

// DBName builds a valid database name from parts.
func DBName(parts ...string) string {
	n := unsafe.ReplaceAllString(strings.ToLower(strings.Join(parts, "_")), "_")
	if len(n) > 60 {
		n = n[:60]
	}
	return n
}

// Create drops and recreates a database and connects to it.
func Create(ctx context.Context, adminDSN, name string) (*DB, error) {
	admin, err := pgx.Connect(ctx, adminDSN)
	if err != nil {
		return nil, err
	}
	defer admin.Close(ctx)
	id := pgx.Identifier{name}.Sanitize()
	if _, err := admin.Exec(ctx, "drop database if exists "+id+" with (force)"); err != nil {
		return nil, err
	}
	if _, err := admin.Exec(ctx, "create database "+id); err != nil {
		return nil, err
	}
	dsn, err := WithDB(adminDSN, name)
	if err != nil {
		return nil, err
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return nil, err
	}
	return &DB{Name: name, Conn: conn, admin: adminDSN}, nil
}

// Exec runs one or more statements (simple protocol) and commits them.
func (d *DB) Exec(ctx context.Context, sql string) error {
	if strings.TrimSpace(sql) == "" {
		return nil
	}
	_, err := d.Conn.Exec(ctx, sql)
	return cleanErr(err)
}

// Try runs statements inside a transaction that is always rolled back.
func (d *DB) Try(ctx context.Context, sqls ...string) error {
	tx, err := d.Conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // rollback is the point
	for _, s := range sqls {
		if strings.TrimSpace(s) == "" {
			continue
		}
		if _, err := tx.Exec(ctx, s); err != nil {
			return cleanErr(err)
		}
	}
	return nil
}

func cleanErr(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s", strings.TrimSpace(err.Error()))
}

// Drop closes the connection and drops the database.
func (d *DB) Drop(ctx context.Context) {
	d.Conn.Close(ctx)
	admin, err := pgx.Connect(ctx, d.admin)
	if err != nil {
		return
	}
	defer admin.Close(ctx)
	_, _ = admin.Exec(ctx, "drop database if exists "+pgx.Identifier{d.Name}.Sanitize()+" with (force)")
}

// TestResult is the outcome of running a candidate and its tests.
type TestResult struct {
	Passed   int      `json:"passed"`
	Total    int      `json:"total"`
	Failures []string `json:"failures,omitempty"`
	// Setup is the error creating the candidate itself (no test ran).
	Setup string `json:"setup_error,omitempty"`
}

func (r TestResult) OK() bool { return r.Setup == "" && r.Total > 0 && r.Passed == r.Total }

func (r TestResult) Rate() float64 {
	if r.Total == 0 {
		return 0
	}
	return float64(r.Passed) / float64(r.Total)
}

func (r TestResult) String() string {
	if r.Setup != "" {
		return "failed to create: " + r.Setup
	}
	s := fmt.Sprintf("%d / %d tests passed", r.Passed, r.Total)
	if len(r.Failures) > 0 {
		s += ": " + strings.Join(r.Failures, "; ")
	}
	return s
}

// Test is one named test.
type Test struct {
	Name string `json:"name"`
	SQL  string `json:"sql"`
}

// TryEach creates the candidate inside a transaction, then runs each test in its own savepoint,
// rolled back after the test whether it passed or not, so one test neither hides nor feeds the
// next, and rolls everything back.
func (d *DB) TryEach(ctx context.Context, setup string, tests []Test) TestResult {
	var res TestResult
	res.Total = len(tests)
	tx, err := d.Conn.Begin(ctx)
	if err != nil {
		res.Setup = err.Error()
		return res
	}
	defer tx.Rollback(ctx) //nolint:errcheck // rollback is the point
	if strings.TrimSpace(setup) != "" {
		if _, err := tx.Exec(ctx, setup); err != nil {
			res.Setup = cleanErr(err).Error()
			return res
		}
	}
	for i, t := range tests {
		name := t.Name
		if name == "" {
			name = fmt.Sprintf("test %d", i+1)
		}
		if _, err := tx.Exec(ctx, "savepoint t"); err != nil {
			res.Setup = err.Error()
			return res
		}
		// A test passes only when its SQL ran without error. One that runs no statement (empty,
		// blank or only comments, so Postgres returns no command tag) proves nothing.
		tag, err := tx.Exec(ctx, t.SQL)
		switch {
		case err != nil:
			res.Failures = append(res.Failures, name+": "+cleanErr(err).Error())
		case strings.TrimSpace(t.SQL) == "" || tag.String() == "":
			res.Failures = append(res.Failures, name+": the test runs no SQL")
		default:
			res.Passed++
		}
		// Every test starts from the candidate alone: a passing test's writes are undone too.
		if _, err := tx.Exec(ctx, "rollback to savepoint t"); err != nil {
			res.Setup = err.Error()
			return res
		}
		if _, err := tx.Exec(ctx, "release savepoint t"); err != nil {
			res.Setup = err.Error()
			return res
		}
	}
	return res
}
