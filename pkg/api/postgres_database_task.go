package api

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// PostgresTaskSQLCommand is the reserved argv[0] of a database task's SQL
// (ADR-20261204214006): SQL on a database no app is bound to. guest-init
// handles it itself: it reads the script from the session's stdin, checks its
// size and SHA-256 against argv, connects with the credential held in the
// named environment variable, sets statement_timeout, and prints one JSON
// line (PostgresTaskSQLResult) per result. argv is
//
//	__gregale_sql_v2__ ENV_KEY MODE SHA256_HEX BYTES MAX_ROWS TIMEOUT_SECONDS
//
// Read mode runs one statement over the extended protocol inside a READ ONLY
// transaction that is always rolled back. Write mode sends the script as one
// simple-protocol query, as a schema run does. It runs only as an
// interactive task without a tty or shell, and never as an app task: apid and
// the state layer refuse it there.
const PostgresTaskSQLCommand = "__gregale_sql_v2__"

// PostgresTaskSQLMode is how a database task runs its script.
type PostgresTaskSQLMode string

const (
	// PostgresTaskSQLRead runs one statement read-only and rolls back.
	PostgresTaskSQLRead PostgresTaskSQLMode = "read"
	// PostgresTaskSQLWrite sends the script as one simple-protocol query: its
	// statements run in one implicit transaction unless it manages its own.
	PostgresTaskSQLWrite PostgresTaskSQLMode = "write"
)

// Valid reports whether m is a known mode.
func (m PostgresTaskSQLMode) Valid() bool {
	return m == PostgresTaskSQLRead || m == PostgresTaskSQLWrite
}

// IsPostgresTaskSQLCommand reports whether command names the database task
// SQL built-in, valid or not.
func IsPostgresTaskSQLCommand(command []string) bool {
	return len(command) > 0 && command[0] == PostgresTaskSQLCommand
}

// PostgresTaskSQLCommandFor is the task argv that runs script in mode with
// the credential in envKey, keeping at most maxRows rows per result and
// stopping each statement after timeoutSeconds.
func PostgresTaskSQLCommandFor(envKey string, mode PostgresTaskSQLMode, script []byte, maxRows, timeoutSeconds int) []string {
	return PostgresTaskSQLCommandForDigest(envKey, mode, sha256.Sum256(script), len(script), maxRows, timeoutSeconds)
}

// PostgresTaskSQLCommandForDigest is PostgresTaskSQLCommandFor for a script
// known only by its SHA-256 and size, as a database task stores it.
func PostgresTaskSQLCommandForDigest(envKey string, mode PostgresTaskSQLMode, sum [sha256.Size]byte, size, maxRows, timeoutSeconds int) []string {
	return []string{
		PostgresTaskSQLCommand, envKey, string(mode), hex.EncodeToString(sum[:]),
		strconv.Itoa(size), strconv.Itoa(maxRows), strconv.Itoa(timeoutSeconds),
	}
}

// PostgresTaskSQLCommandArgs is a parsed database task SQL argv.
type PostgresTaskSQLCommandArgs struct {
	EnvKey         string
	Mode           PostgresTaskSQLMode
	SHA256         [sha256.Size]byte
	Bytes          int
	MaxRows        int
	TimeoutSeconds int
}

// ParsePostgresTaskSQLCommand checks the built-in's exact argv: a valid
// environment key, a known mode, a lowercase hex SHA-256, a script of 1 to
// PostgresSchemaRunMaxBytes bytes, 1 to PostgresDatabaseTaskMaxRows rows and a
// timeout of 1 to PostgresSchemaRunMaxTimeoutSeconds seconds, each number in
// canonical decimal.
func ParsePostgresTaskSQLCommand(command []string) (PostgresTaskSQLCommandArgs, bool) {
	if len(command) != 7 || command[0] != PostgresTaskSQLCommand || ValidateEnvKey(command[1]) != nil {
		return PostgresTaskSQLCommandArgs{}, false
	}
	args := PostgresTaskSQLCommandArgs{EnvKey: command[1], Mode: PostgresTaskSQLMode(command[2])}
	if !args.Mode.Valid() {
		return PostgresTaskSQLCommandArgs{}, false
	}
	sum, err := hex.DecodeString(command[3])
	if err != nil || len(sum) != sha256.Size || hex.EncodeToString(sum) != command[3] {
		return PostgresTaskSQLCommandArgs{}, false
	}
	copy(args.SHA256[:], sum)
	var ok bool
	if args.Bytes, ok = canonicalIntIn(command[4], 1, PostgresSchemaRunMaxBytes); !ok {
		return PostgresTaskSQLCommandArgs{}, false
	}
	if args.MaxRows, ok = canonicalIntIn(command[5], 1, PostgresDatabaseTaskMaxRows); !ok {
		return PostgresTaskSQLCommandArgs{}, false
	}
	if args.TimeoutSeconds, ok = canonicalIntIn(command[6], 1, PostgresSchemaRunMaxTimeoutSeconds); !ok {
		return PostgresTaskSQLCommandArgs{}, false
	}
	return args, true
}

// ValidPostgresTaskSQLCommand checks the built-in's shape: interactive, no
// tty, no shell, and a well-formed argv.
func ValidPostgresTaskSQLCommand(command []string, shell, interactive, tty bool) bool {
	if shell || !interactive || tty {
		return false
	}
	_, ok := ParsePostgresTaskSQLCommand(command)
	return ok
}

// PostgresTaskSQLResult is one line of the built-in's stdout: one result of
// the script, in the order PostgreSQL returned them. Once a line would pass
// PostgresDatabaseTaskMaxOutputBytes, a last line with an empty command, no
// columns and Truncated set prints instead, and no line follows it.
type PostgresTaskSQLResult struct {
	// Command is the result's command tag, such as "SELECT 3" or
	// "CREATE TABLE". It is empty when the built-in stopped reading the
	// result before PostgreSQL sent its tag: a read cut short at a cap.
	Command string                  `json:"command"`
	Columns []PostgresTaskSQLColumn `json:"columns"`
	// Rows holds each kept row's values in PostgreSQL text form; nil is NULL.
	// A value that is not valid UTF-8 is written as \x and its bytes in
	// hex, and NonUTF8 is set.
	Rows [][]*string `json:"rows"`
	// Truncated is true when the row cap or the output cap dropped rows.
	Truncated bool `json:"truncated"`
	// NonUTF8 is true when a kept value was not valid UTF-8 and is written
	// in hex.
	NonUTF8 bool `json:"non_utf8,omitempty"`
}

// PostgresTaskSQLColumn names one result column and its type OID.
type PostgresTaskSQLColumn struct {
	Name    string `json:"name"`
	TypeOID uint32 `json:"type_oid"`
}

// canonicalIntIn parses s as a decimal integer in [lo, hi] written without
// sign, leading zeros or spaces.
func canonicalIntIn(s string, lo, hi int) (int, bool) {
	n, err := strconv.Atoi(s)
	if err != nil || n < lo || n > hi || strconv.Itoa(n) != s {
		return 0, false
	}
	return n, true
}

// PostgresDatabaseTaskEnvKey is the environment key schedd delivers a
// database task's one credential under (ADR-20261204214006 §4).
const PostgresDatabaseTaskEnvKey = "DATABASE_URL"

// PostgresDatabaseTaskManifest is the app.json imaged bakes into the
// platform database task layer (ADR-20261204214006 §5). guest-init's app task
// mode loads an app manifest before it runs a command, and a database task VM
// has no app. The entrypoint is never run: the layer also carries the app task
// marker, so guest-init never starts an app, and schedd sends only the SQL
// built-in. It sets no environment, so the task's credential is the only
// value the built-in can read.
func PostgresDatabaseTaskManifest() AppManifest {
	return AppManifest{
		Entrypoint: []string{"/bin/postgres-database-task-placeholder"},
		Port:       DefaultAppPort,
		Healthz:    "/healthz",
		HealthPath: "/healthz",
	}
}

// PostgresDatabaseTaskAuditAction is the audit action apid records for an
// admitted database task.
const PostgresDatabaseTaskAuditAction = "postgres.database_task"

const (
	// CodePostgresDatabaseBound refuses a database task on a database an app
	// is bound to: SQL then goes through the app (ADR-20261204214006 §2).
	CodePostgresDatabaseBound = "postgres_database_bound"
	// CodePostgresDatabaseTaskActive refuses a database task while another
	// task of the same database is in progress.
	CodePostgresDatabaseTaskActive = "postgres_database_task_active"
	// CodePostgresDatabaseNotReady refuses a database task on a database
	// that is provisioning, failed or being deleted.
	CodePostgresDatabaseNotReady = "postgres_database_not_ready"
	// CodePostgresDatabaseTaskUnsupported refuses a database task on a
	// database whose backend cannot issue the console login a task runs as
	// (ADR-20261204214006 §4).
	CodePostgresDatabaseTaskUnsupported = "postgres_database_task_unsupported"
)

// CreatePostgresDatabaseTaskRequest asks to run a script on a managed
// database that no app is bound to (ADR-20261204214006). The script itself
// travels over the task's attach session; the request names only its
// SHA-256 and size.
type CreatePostgresDatabaseTaskRequest struct {
	Mode         PostgresTaskSQLMode `json:"mode"`
	ScriptSHA256 string              `json:"script_sha256"`
	ScriptBytes  int                 `json:"script_bytes"`
	// MaxRows defaults to PostgresDatabaseTaskDefaultRows.
	MaxRows int `json:"max_rows,omitempty"`
	// TimeoutSeconds defaults to PostgresDatabaseTaskReadTimeoutSeconds in
	// read mode and PostgresSchemaRunDefaultTimeoutSeconds in write mode.
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
}

// ResolvedPostgresDatabaseTaskRequest is a checked request with its
// defaults filled in.
type ResolvedPostgresDatabaseTaskRequest struct {
	Mode           PostgresTaskSQLMode
	ScriptSHA256   [sha256.Size]byte
	ScriptBytes    int
	MaxRows        int
	TimeoutSeconds int
}

// Resolve checks the request and fills in its defaults. A value past a limit
// names the limit and the value asked for.
func (r CreatePostgresDatabaseTaskRequest) Resolve() (ResolvedPostgresDatabaseTaskRequest, *Problem) {
	out := ResolvedPostgresDatabaseTaskRequest{Mode: r.Mode, ScriptBytes: r.ScriptBytes, MaxRows: r.MaxRows, TimeoutSeconds: r.TimeoutSeconds}
	if !r.Mode.Valid() {
		return out, ErrValidation("mode must be read or write")
	}
	sum, err := hex.DecodeString(r.ScriptSHA256)
	if err != nil || len(sum) != sha256.Size || hex.EncodeToString(sum) != r.ScriptSHA256 {
		return out, ErrValidation("script_sha256 must be the script's SHA-256 in lowercase hex")
	}
	copy(out.ScriptSHA256[:], sum)
	if out.MaxRows == 0 {
		out.MaxRows = PostgresDatabaseTaskDefaultRows
	}
	if out.TimeoutSeconds == 0 {
		out.TimeoutSeconds = PostgresDatabaseTaskReadTimeoutSeconds
		if out.Mode == PostgresTaskSQLWrite {
			out.TimeoutSeconds = PostgresSchemaRunDefaultTimeoutSeconds
		}
	}
	for _, check := range []struct {
		name          string
		value, lo, hi int
	}{
		{"script_bytes", out.ScriptBytes, 1, PostgresSchemaRunMaxBytes},
		{"max_rows", out.MaxRows, 1, PostgresDatabaseTaskMaxRows},
		{"timeout_seconds", out.TimeoutSeconds, 1, PostgresSchemaRunMaxTimeoutSeconds},
	} {
		if check.value < check.lo || check.value > check.hi {
			return out, ErrValidation(check.name + " must be from " + strconv.Itoa(check.lo) + " to " + strconv.Itoa(check.hi) +
				"; got " + strconv.Itoa(check.value) + " (see " + PostgresDatabaseTaskDocsURL + ")")
		}
	}
	return out, nil
}

// PostgresDatabaseTaskResponse is one database task. Attach is set only in
// the create response: the one-time credential that opens the session the
// script travels over.
type PostgresDatabaseTaskResponse struct {
	ID                string              `json:"id"`
	DatabaseID        string              `json:"database_id"`
	Mode              PostgresTaskSQLMode `json:"mode"`
	ScriptSHA256      string              `json:"script_sha256"`
	ScriptBytes       int                 `json:"script_bytes"`
	MaxRows           int                 `json:"max_rows"`
	TimeoutSeconds    int                 `json:"timeout_seconds"`
	Status            string              `json:"status"`
	ExitCode          *int                `json:"exit_code,omitempty"`
	FailureCode       string              `json:"failure_code,omitempty"`
	FailureMessage    string              `json:"failure_message,omitempty"`
	CancelRequestedAt *time.Time          `json:"cancel_requested_at,omitempty"`
	StartedAt         *time.Time          `json:"started_at,omitempty"`
	FinishedAt        *time.Time          `json:"finished_at,omitempty"`
	CreatedAt         time.Time           `json:"created_at"`
	Attach            *AppTaskAttachInfo  `json:"attach,omitempty"`
}

// PostgresDatabaseTaskAttachPath is the gateway endpoint for one database
// task's session.
func PostgresDatabaseTaskAttachPath(databaseID, taskID string) string {
	return "/v1/postgres/databases/" + url.PathEscape(databaseID) + "/tasks/" + url.PathEscape(taskID) + "/attach"
}

// ErrPostgresDatabaseBound refuses a database task on a database with a
// binding, naming the apps to use instead.
func ErrPostgresDatabaseBound(apps string) *Problem {
	return NewProblem(http.StatusConflict, CodePostgresDatabaseBound, "Database is bound to an app",
		"this database is bound to "+apps+"; SQL on a bound database runs through the app, so schema changes stay visible to its rollbacks").
		WithHint("Use `gregale postgres query <database> --app <app>` or `gregale postgres schema-run <database> --app <app>`.")
}

// ErrPostgresDatabaseTaskActive refuses a second database task while one of
// the same database is in progress.
func ErrPostgresDatabaseTaskActive() *Problem {
	return NewProblem(http.StatusConflict, CodePostgresDatabaseTaskActive, "Another task is running",
		"one task per database runs at a time; wait for the current one to finish and try again")
}

// ErrPostgresDatabaseNotReady refuses a database task on a database that is
// not ready to run SQL.
func ErrPostgresDatabaseNotReady(state string) *Problem {
	return NewProblem(http.StatusConflict, CodePostgresDatabaseNotReady, "Database is not ready",
		"this database is "+state+"; a database task runs only on a ready database").
		WithHint("Check its state with `gregale postgres get <database>` and try again once it is ready.")
}

// ErrPostgresDatabaseTaskUnsupported refuses a database task on a database
// whose backend cannot issue a task its own login.
func ErrPostgresDatabaseTaskUnsupported() *Problem {
	return NewProblem(http.StatusNotImplemented, CodePostgresDatabaseTaskUnsupported, "Database tasks are not supported",
		"this database's backend cannot issue the login a database task runs as").
		WithHint("Bind the database to an app and use `gregale postgres query <database> --app <app>`.").
		WithDocs(PostgresDatabaseTaskDocsURL)
}
