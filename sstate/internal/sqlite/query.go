package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/nickstrad/lab-tools/sstate/internal/domain"
	sqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// ErrWriteRefused marks an ad-hoc query that tried to write or was not a
// single read statement. Writes go through sstate commands only.
var ErrWriteRefused = errors.New("query refused: only a single read-only statement is allowed; writes go through sstate commands")

// MaxQueryLen bounds ad-hoc query text.
const MaxQueryLen = 256 * 1024

// QueryResult is a bounded ad-hoc query result. Values are nil, int64,
// float64 or string (BLOBs are returned as strings).
type QueryResult struct {
	Columns   []string
	Rows      [][]any
	Truncated bool
}

// readPragmas are the PRAGMAs an ad-hoc query may run (no assignments).
var readPragmas = map[string]bool{
	"table_info": true, "table_xinfo": true, "table_list": true, "index_list": true, "index_info": true,
	"index_xinfo": true, "foreign_key_list": true, "user_version": true, "schema_version": true,
	"database_list": true, "compile_options": true, "quick_check": true, "integrity_check": true,
	"journal_mode": true, "foreign_key_check": true, "collation_list": true, "function_list": true,
}

// PrepareQuery checks query text: valid UTF-8, exactly one statement
// (comments and a trailing ';' allowed), starting with SELECT, WITH,
// VALUES, EXPLAIN or a read-only PRAGMA. It returns the statement without
// the trailing semicolon. This is a usability check layered on top of the
// read-only connection, which is the actual enforcement.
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
		return "", fmt.Errorf("%w: unterminated string, identifier or comment", domain.ErrInvalid)
	}
	if strings.TrimSpace(stripComments(rest)) != "" {
		return "", fmt.Errorf("%w (found more than one statement)", ErrWriteRefused)
	}
	body := strings.TrimSpace(stripComments(stmt))
	if body == "" {
		return "", fmt.Errorf("%w: empty query", domain.ErrInvalid)
	}
	word := strings.ToUpper(firstWord(body))
	switch word {
	case "SELECT", "WITH", "VALUES", "EXPLAIN":
	case "PRAGMA":
		rest := strings.TrimSpace(body[len("PRAGMA"):])
		name := strings.ToLower(firstWord(rest))
		if strings.Contains(rest, "=") || !readPragmas[strings.TrimPrefix(name, "main.")] {
			return "", fmt.Errorf("%w (PRAGMA %s: assignments and unlisted pragmas are refused)", ErrWriteRefused, name)
		}
	default:
		return "", fmt.Errorf("%w (statement starts with %s)", ErrWriteRefused, word)
	}
	return strings.TrimSpace(stmt), nil
}

func firstWord(s string) string {
	end := strings.IndexFunc(s, func(r rune) bool { return !(unicode.IsLetter(r) || r == '_' || r == '.' || unicode.IsDigit(r)) })
	if end < 0 {
		return s
	}
	return s[:end]
}

// splitStatement returns the text up to the first top-level ';' and the
// rest after it. ok is false if a quote or block comment is unterminated.
func splitStatement(s string) (stmt, rest string, ok bool) {
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '\'', '"', '`':
			j := strings.IndexByte(s[i+1:], c)
			if j < 0 {
				return "", "", false
			}
			i += j + 1 // doubled quotes just re-enter the quoted state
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

// stripComments removes -- and /* */ comments outside quotes (and any
// further ';', which only separates empty statements in a valid tail).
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

func readOnlyDSN(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(abs)}
	return u.String() + fmt.Sprintf("?mode=ro&_query_only=1&_busy_timeout=%d", BusyTimeout.Milliseconds()), nil
}

// Query runs one read-only statement against dir's database on a separate
// connection opened with mode=ro, PRAGMA query_only=ON, ATTACH disabled and a
// deny-by-default authorizer, returning at most
// limit rows (Truncated reports more were available). timeout bounds the
// whole query.
func Query(ctx context.Context, dir, text string, limit int, timeout time.Duration) (QueryResult, error) {
	if limit < 1 || timeout <= 0 {
		return QueryResult{}, fmt.Errorf("%w: limit must be at least 1 and timeout positive", domain.ErrInvalid)
	}
	stmt, err := PrepareQuery(text)
	if err != nil {
		return QueryResult{}, err
	}
	path := filepath.Join(dir, DBName)
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return QueryResult{}, fmt.Errorf("%s: %w", dir, ErrNotInitialized)
	} else if err != nil {
		return QueryResult{}, err
	}
	dsn, err := readOnlyDSN(path)
	if err != nil {
		return QueryResult{}, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return QueryResult{}, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, err := db.Conn(ctx)
	if err != nil {
		return QueryResult{}, wrapQueryErr(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `PRAGMA query_only = ON`); err != nil {
		return QueryResult{}, wrapQueryErr(err)
	}
	if err := lockDown(conn); err != nil {
		return QueryResult{}, err
	}
	rows, err := conn.QueryContext(ctx, stmt)
	if err != nil {
		return QueryResult{}, wrapQueryErr(err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return QueryResult{}, wrapQueryErr(err)
	}
	res := QueryResult{Columns: append([]string{}, cols...), Rows: [][]any{}}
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
			return QueryResult{}, wrapQueryErr(err)
		}
		for i, v := range vals {
			switch x := v.(type) {
			case []byte:
				vals[i] = string(x)
			case time.Time:
				vals[i] = x.UTC().Format(time.RFC3339Nano)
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
		return QueryResult{}, wrapQueryErr(err)
	}
	if ctx.Err() != nil {
		return QueryResult{}, fmt.Errorf("query timed out after %s", timeout)
	}
	return res, nil
}

// pragmasWithArg are read-only pragmas whose argument names a table or
// index (or a check depth) rather than assigning a value.
var pragmasWithArg = map[string]bool{"table_info": true, "table_xinfo": true, "index_list": true, "index_info": true,
	"index_xinfo": true, "foreign_key_list": true, "foreign_key_check": true, "quick_check": true, "integrity_check": true, "table_list": true}

// readOnlyAuthorizer is a deny-by-default SQLite authorizer: only reads,
// SELECT, recursive CTEs, functions (except load_extension) and listed
// read-only pragmas compile.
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

// lockDown installs the read-only authorizer and forbids ATTACH on conn.
func lockDown(conn *sql.Conn) error {
	if _, err := sqlite.Limit(conn, sqlite3.SQLITE_LIMIT_ATTACHED, 0); err != nil {
		return fmt.Errorf("configure read-only connection: %w", err)
	}
	return conn.Raw(func(dc any) error {
		reg, ok := dc.(sqlite.AuthorizerRegisterer)
		if !ok {
			return errors.New("configure read-only connection: driver has no authorizer")
		}
		return reg.RegisterAuthorizer(readOnlyAuthorizer)
	})
}

func wrapQueryErr(err error) error {
	var se *sqlite.Error
	if errors.As(err, &se) {
		switch se.Code() & 0xff {
		case sqlite3.SQLITE_READONLY, sqlite3.SQLITE_AUTH, sqlite3.SQLITE_PERM, sqlite3.SQLITE_ERROR:
			if se.Code()&0xff == sqlite3.SQLITE_ERROR && !strings.Contains(err.Error(), "not authorized") && !strings.Contains(err.Error(), "too many attached") {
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
