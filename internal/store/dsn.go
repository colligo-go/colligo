package store

import (
	"context"
	"database/sql/driver"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"modernc.org/sqlite"
)

// JournalMode is the journal mode of CONTRACT.md §2: WAL on a filesystem known
// to be local, DELETE on any other.
type JournalMode string

const (
	JournalWAL    JournalMode = "wal"
	JournalDelete JournalMode = "delete"
)

const busyTimeoutMS = 5000

func dsnFor(abs string, mode JournalMode) string {
	location := url.URL{Scheme: "file", Path: abs}
	query := url.Values{}
	query.Add("_pragma", "foreign_keys(1)")
	query.Add("_pragma", "journal_mode("+strings.ToUpper(string(mode))+")")
	query.Add("_pragma", "synchronous(NORMAL)")
	query.Add("_pragma", "busy_timeout("+strconv.Itoa(busyTimeoutMS)+")")
	query.Set("_txlock", "immediate")
	location.RawQuery = query.Encode()
	return location.String()
}

type connector struct {
	dsn    string
	driver *sqlite.Driver
}

func newConnector(dsn string) *connector {
	d := &sqlite.Driver{}
	d.RegisterConnectionHook(verifyPragmas)
	return &connector{dsn: dsn, driver: d}
}

func (c *connector) Connect(ctx context.Context) (driver.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return c.driver.Open(c.dsn)
}

func (c *connector) Driver() driver.Driver { return c.driver }

type requestedPragma struct {
	pragma string
	want   string
}

func requestedPragmas(dsn string) ([]requestedPragma, error) {
	_, rawQuery, _ := strings.Cut(dsn, "?")
	query, err := url.ParseQuery(rawQuery)
	if err != nil {
		return nil, err
	}
	var out []requestedPragma
	for _, p := range query["_pragma"] {
		pragma, value, ok := strings.Cut(p, "(")
		if !ok || !strings.HasSuffix(value, ")") {
			return nil, fmt.Errorf("malformed _pragma %q", p)
		}
		pragma = strings.ToLower(strings.TrimSpace(pragma))
		out = append(out, requestedPragma{pragma: pragma, want: expectedValue(pragma, strings.TrimSuffix(value, ")"))})
	}
	return out, nil
}

func expectedValue(pragma, requested string) string {
	value := strings.ToLower(strings.TrimSpace(requested))
	if pragma != "synchronous" {
		return value
	}
	switch value {
	case "off":
		return "0"
	case "normal":
		return "1"
	case "full":
		return "2"
	case "extra":
		return "3"
	}
	return value
}

func verifyPragmas(conn sqlite.ExecQuerierContext, dsn string) error {
	requested, err := requestedPragmas(dsn)
	if err != nil {
		return err
	}
	for _, r := range requested {
		got, err := readPragma(conn, r.pragma)
		if err != nil {
			return err
		}
		if got != r.want {
			return &PragmaError{Pragma: r.pragma, Want: r.want, Got: got}
		}
	}
	return nil
}

func readPragma(conn sqlite.ExecQuerierContext, pragma string) (string, error) {
	rows, err := conn.QueryContext(context.Background(), "PRAGMA "+pragma, nil)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	values := make([]driver.Value, len(rows.Columns()))
	if err := rows.Next(values); err != nil {
		return "", fmt.Errorf("PRAGMA %s returned no row: %w", pragma, err)
	}
	switch v := values[0].(type) {
	case []byte:
		return strings.ToLower(string(v)), nil
	case string:
		return strings.ToLower(v), nil
	default:
		return fmt.Sprint(v), nil
	}
}
