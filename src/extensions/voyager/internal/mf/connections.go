package mf

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"strings"
	"time"

	_ "github.com/microsoft/go-mssqldb" // the SQL Server driver, for TestConnection
)

// SavedConnection is a source connection a project has submitted from, without its password.
type SavedConnection struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Masked string `json:"url"` // the URL with the password hidden (xxxxx)
}

// MaskURL hides a URL's password, in its user part or in a password or pwd parameter. A URL that
// doesn't parse isn't shown at all.
func MaskURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "(a connection URL that can't be read)"
	}
	if u.RawQuery != "" {
		q := u.Query()
		masked := false
		for k := range q {
			if strings.EqualFold(k, "password") || strings.EqualFold(k, "pwd") {
				q.Set(k, "xxxxx")
				masked = true
			}
		}
		if masked {
			u.RawQuery = q.Encode()
		}
	}
	return u.Redacted()
}

// Connections lists a project's saved source connections.
func (e *Env) Connections(ctx context.Context, project string) ([]SavedConnection, error) {
	rows, err := e.Store.DB.Query(ctx, "select name, kind, url from connections where project=$1 order by name", project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SavedConnection{}
	for rows.Next() {
		var c SavedConnection
		var raw string
		if err := rows.Scan(&c.Name, &c.Kind, &raw); err != nil {
			return nil, err
		}
		c.Masked = MaskURL(raw)
		out = append(out, c)
	}
	return out, rows.Err()
}

// DeleteConnection forgets a saved connection. Migrations queued with it keep their own copy.
func (e *Env) DeleteConnection(ctx context.Context, project, name string) error {
	res, err := e.Store.DB.Exec(ctx, "delete from connections where project=$1 and name=$2", project, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("project %s has no connection %s", project, name)
	}
	return nil
}

// UseConnection turns what a submission gave into the connection its migration keeps: a
// saved:NAME is looked up in the project, an env:NAME is kept as it is, and a URL is checked and
// saved in the project under name (default: its host), so the next submission, or an agent, can
// name it without the password.
func (e *Env) UseConnection(ctx context.Context, project, kind, connection, name string) (string, error) {
	if kind == "" {
		kind = "sqlserver"
	}
	if saved, ok := strings.CutPrefix(connection, "saved:"); ok {
		var raw string
		if err := e.Store.DB.QueryRow(ctx, "select url from connections where project=$1 and name=$2", project, saved).Scan(&raw); err != nil {
			return "", fmt.Errorf("project %s has no saved connection %s", project, saved)
		}
		return raw, nil
	}
	dsn, err := ResolveConnection(kind, connection)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(connection, "env:") {
		return connection, nil
	}
	if name == "" {
		if u, err := url.Parse(dsn); err == nil {
			name = u.Hostname()
		}
	}
	if name != "" {
		if _, err := e.Store.DB.Exec(ctx, `insert into connections(project, name, kind, url) values($1,$2,$3,$4)
			on conflict(project, name) do update set kind=excluded.kind, url=excluded.url`, project, name, kind, connection); err != nil {
			return "", err
		}
	}
	return connection, nil
}

// TestConnection logs in to a source server and lists the databases the login can see (system
// databases left out). connection is a URL, env:NAME, or saved:NAME of project.
func (e *Env) TestConnection(ctx context.Context, project, kind, connection string) ([]string, error) {
	if saved, ok := strings.CutPrefix(connection, "saved:"); ok {
		if err := e.Store.DB.QueryRow(ctx, "select url from connections where project=$1 and name=$2", project, saved).Scan(&connection); err != nil {
			return nil, fmt.Errorf("project %s has no saved connection %s", project, saved)
		}
	}
	dsn, err := ResolveConnection(kind, connection)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlserver", dsn)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	rows, err := db.QueryContext(ctx, "select name from sys.databases where database_id > 4 and state = 0 order by name")
	if err != nil {
		return nil, fmt.Errorf("can't log in to %s: %w", DescribeConnection(kind, connection), err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}
