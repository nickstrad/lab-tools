package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	sqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// MaxQueryLen bounds ad-hoc SQL query length.
const MaxQueryLen = 256 * 1024

// QueryResult is a bounded ad-hoc read-only query result.
type QueryResult struct {
	Columns   []string `json:"columns"`
	Rows      [][]any  `json:"rows"`
	Truncated bool     `json:"truncated"`
}

var readPragmas = map[string]bool{
	"table_info": true, "table_xinfo": true, "table_list": true, "index_list": true,
	"index_info": true, "index_xinfo": true, "foreign_key_list": true, "user_version": true,
	"schema_version": true, "database_list": true, "compile_options": true, "quick_check": true,
	"integrity_check": true, "journal_mode": true, "foreign_key_check": true,
	"collation_list": true, "function_list": true,
}

var pragmasWithArg = map[string]bool{
	"table_info": true, "table_xinfo": true, "index_list": true, "index_info": true,
	"index_xinfo": true, "foreign_key_list": true, "foreign_key_check": true,
	"quick_check": true, "integrity_check": true, "table_list": true,
}

// PrepareQuery validates ad-hoc SQL text as a single read-only statement.
// This is a usability guard layered on top of the locked-down read-only SQLite
// connection (mode=ro + query_only=ON + ATTACH=0 + deny-by-default authorizer).
func PrepareQuery(text string) (string, error) {
	if len(text) > MaxQueryLen {
		return "", fmt.Errorf("%w: query longer than %d bytes", domain.ErrInvalid, MaxQueryLen)
	}
	text, err := domain.CleanText("query", text, MaxQueryLen)
	if err != nil {
		return "", err
	}
	stmt, rest, ok := splitStatement(text)
	if !ok {
		return "", fmt.Errorf("%w: unterminated string, identifier, or comment", domain.ErrInvalid)
	}
	if strings.TrimSpace(stripComments(rest)) != "" {
		return "", fmt.Errorf("%w (multiple statements are not allowed)", ErrWriteRefused)
	}
	body := strings.TrimSpace(stripComments(stmt))
	if body == "" {
		return "", fmt.Errorf("%w: empty query", domain.ErrInvalid)
	}
	word := strings.ToUpper(firstWord(body))
	switch word {
	case "SELECT", "WITH", "VALUES", "EXPLAIN":
	case "PRAGMA":
		tail := strings.TrimSpace(body[len("PRAGMA"):])
		name := strings.ToLower(firstWord(tail))
		if strings.Contains(tail, "=") || !readPragmas[strings.TrimPrefix(name, "main.")] {
			return "", fmt.Errorf("%w (PRAGMA %s is not allowed)", ErrWriteRefused, name)
		}
	default:
		return "", fmt.Errorf("%w (statement starts with %s)", ErrWriteRefused, word)
	}
	return strings.TrimSpace(stmt), nil
}

func firstWord(s string) string {
	end := strings.IndexFunc(s, func(r rune) bool {
		return !(unicode.IsLetter(r) || r == '_' || r == '.' || unicode.IsDigit(r))
	})
	if end < 0 {
		return s
	}
	return s[:end]
}

func splitStatement(s string) (stmt, rest string, ok bool) {
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '\'', '"', '`':
			j := strings.IndexByte(s[i+1:], c)
			if j < 0 {
				return "", "", false
			}
			i += j + 1
		case '[':
			j := strings.IndexByte(s[i+1:], ']')
			if j < 0 {
				return "", "", false
			}
			i += j + 1
		case '-':
			if i+1 < len(s) && s[i+1] == '-' {
				j := strings.IndexByte(s[i:], '\n')
				if j < 0 {
					return s, "", true
				}
				i += j
			}
		case '/':
			if i+1 < len(s) && s[i+1] == '*' {
				j := strings.Index(s[i+2:], "*/")
				if j < 0 {
					return "", "", false
				}
				i += j + 3
			}
		case ';':
			return s[:i], s[i+1:], true
		}
	}
	return s, "", true
}

func stripComments(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\'' || c == '"' || c == '`':
			j := strings.IndexByte(s[i+1:], c)
			if j < 0 {
				b.WriteString(s[i:])
				return b.String()
			}
			b.WriteString(s[i : i+j+2])
			i += j + 1
		case c == '-' && i+1 < len(s) && s[i+1] == '-':
			j := strings.IndexByte(s[i:], '\n')
			if j < 0 {
				return b.String()
			}
			b.WriteByte(' ')
			i += j
		case c == '/' && i+1 < len(s) && s[i+1] == '*':
			j := strings.Index(s[i+2:], "*/")
			if j < 0 {
				return b.String()
			}
			b.WriteByte(' ')
			i += j + 3
		case c == ';':
			b.WriteByte(' ')
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

func readOnlyQueryDSN(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(abs)}
	return u.String() + fmt.Sprintf("?mode=ro&_pragma=query_only(ON)&_pragma=busy_timeout(%d)", BusyTimeoutMS), nil
}

// Query executes a single read-only SQL statement against the store's database
// on a separate locked-down read-only connection (mode=ro, PRAGMA query_only=ON,
// ATTACH disabled, and a deny-by-default SQLite authorizer).
func (s *Store) Query(ctx context.Context, sqlText string, limit int, timeout time.Duration) (*QueryResult, error) {
	if limit < 1 || timeout <= 0 {
		return nil, fmt.Errorf("%w: limit must be >= 1 and timeout must be > 0", domain.ErrInvalid)
	}
	stmt, err := PrepareQuery(sqlText)
	if err != nil {
		return nil, err
	}
	dsn, err := readOnlyQueryDSN(s.path)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	qctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	conn, err := db.Conn(qctx)
	if err != nil {
		return nil, wrapQueryErr(err)
	}
	defer conn.Close()

	if _, err := conn.ExecContext(qctx, `PRAGMA query_only = ON`); err != nil {
		return nil, wrapQueryErr(err)
	}
	if err := lockDownReadOnlyConn(conn); err != nil {
		return nil, err
	}

	rows, err := conn.QueryContext(qctx, stmt)
	if err != nil {
		return nil, wrapQueryErr(err)
	}
	defer rows.Close()

	cols, err := rows.Columns()
	if err != nil {
		return nil, wrapQueryErr(err)
	}
	res := &QueryResult{
		Columns: append([]string{}, cols...),
		Rows:    [][]any{},
	}
	for rows.Next() {
		if len(res.Rows) == limit {
			res.Truncated = true
			break
		}
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, wrapQueryErr(err)
		}
		for i, v := range vals {
			switch x := v.(type) {
			case []byte:
				vals[i] = string(x)
			case time.Time:
				vals[i] = domain.FormatTime(x)
			case bool:
				if x {
					vals[i] = int64(1)
				} else {
					vals[i] = int64(0)
				}
			}
		}
		res.Rows = append(res.Rows, vals)
	}
	if err := rows.Err(); err != nil {
		return nil, wrapQueryErr(err)
	}
	if qctx.Err() != nil {
		return nil, fmt.Errorf("query timed out after %s", timeout)
	}
	domain.Assert(len(res.Rows) <= limit, "QueryResult row count must not exceed limit")
	return res, nil
}

func readOnlyAuthorizer(action sqlite.AuthorizerActionCode, arg1, arg2, _, _ string) sqlite.AuthorizerReturnCode {
	switch action {
	case sqlite.AuthSelect, sqlite.AuthRead, sqlite.AuthRecursive:
		return sqlite.AuthorizerOK
	case sqlite.AuthFunction:
		if strings.EqualFold(arg2, "load_extension") {
			return sqlite.AuthorizerDeny
		}
		return sqlite.AuthorizerOK
	case sqlite.AuthPragma:
		name := strings.ToLower(arg1)
		if readPragmas[name] && (arg2 == "" || pragmasWithArg[name]) {
			return sqlite.AuthorizerOK
		}
	}
	return sqlite.AuthorizerDeny
}

func lockDownReadOnlyConn(conn *sql.Conn) error {
	if _, err := sqlite.Limit(conn, sqlite3.SQLITE_LIMIT_ATTACHED, 0); err != nil {
		return fmt.Errorf("configure read-only connection: %w", err)
	}
	return conn.Raw(func(dc any) error {
		reg, ok := dc.(sqlite.AuthorizerRegisterer)
		if !ok {
			return errors.New("configure read-only connection: driver does not support authorizer")
		}
		return reg.RegisterAuthorizer(readOnlyAuthorizer)
	})
}

func wrapQueryErr(err error) error {
	var se *sqlite.Error
	if errors.As(err, &se) {
		switch se.Code() & 0xff {
		case sqlite3.SQLITE_READONLY, sqlite3.SQLITE_AUTH, sqlite3.SQLITE_PERM, sqlite3.SQLITE_ERROR:
			if se.Code()&0xff == sqlite3.SQLITE_ERROR &&
				!strings.Contains(err.Error(), "not authorized") &&
				!strings.Contains(err.Error(), "too many attached") {
				break
			}
			return fmt.Errorf("%w: %v", ErrWriteRefused, err)
		case sqlite3.SQLITE_INTERRUPT:
			return errors.New("query interrupted (timeout)")
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.New("query timed out")
	}
	return fmt.Errorf("query failed: %w", err)
}
