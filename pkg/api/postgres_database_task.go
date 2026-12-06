package api

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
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
	sum := sha256.Sum256(script)
	return []string{
		PostgresTaskSQLCommand, envKey, string(mode), hex.EncodeToString(sum[:]),
		strconv.Itoa(len(script)), strconv.Itoa(maxRows), strconv.Itoa(timeoutSeconds),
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
