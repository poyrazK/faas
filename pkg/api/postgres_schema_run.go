package api

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
)

// AppTaskSQLCommand is the reserved argv[0] of a schema run
// (ADR-20261201151132, `gregale postgres migrate`). guest-init handles it
// itself: it reads the script from the session's stdin, checks its size and
// SHA-256 against argv, connects with the migration credential held in the
// named environment variable, and sends the script as one simple-protocol
// query, so a multi-statement script commits or rolls back as a whole. argv is
//
//	__gregale_sql_v1__ ENV_KEY SHA256_HEX BYTES
//
// It runs only as an interactive task without a tty or shell, and only as
// kind schema: the task receives that one credential and nothing else.
const AppTaskSQLCommand = "__gregale_sql_v1__"

// PostgresSchemaRunAuditAction is the audit action apid records for an
// admitted schema run.
const PostgresSchemaRunAuditAction = "postgres.schema_run"

// IsAppTaskSQLCommand reports whether command names the SQL built-in, valid
// or not.
func IsAppTaskSQLCommand(command []string) bool {
	return len(command) > 0 && command[0] == AppTaskSQLCommand
}

// AppTaskSQLCommandFor is the task argv that runs script with the credential
// in envKey.
func AppTaskSQLCommandFor(envKey string, script []byte) []string {
	sum := sha256.Sum256(script)
	return []string{AppTaskSQLCommand, envKey, hex.EncodeToString(sum[:]), strconv.Itoa(len(script))}
}

// AppTaskSQLCommandArgs is a parsed SQL built-in argv.
type AppTaskSQLCommandArgs struct {
	EnvKey string
	SHA256 [sha256.Size]byte
	Bytes  int
}

// ParseAppTaskSQLCommand checks the built-in's exact argv: a valid
// environment key, a lowercase hex SHA-256, and a byte count from 1 to
// PostgresSchemaRunMaxBytes in canonical decimal.
func ParseAppTaskSQLCommand(command []string) (AppTaskSQLCommandArgs, bool) {
	if len(command) != 4 || command[0] != AppTaskSQLCommand || ValidateEnvKey(command[1]) != nil {
		return AppTaskSQLCommandArgs{}, false
	}
	sum, err := hex.DecodeString(command[2])
	if err != nil || len(sum) != sha256.Size || hex.EncodeToString(sum) != command[2] {
		return AppTaskSQLCommandArgs{}, false
	}
	var args AppTaskSQLCommandArgs
	copy(args.SHA256[:], sum)
	size, err := strconv.Atoi(command[3])
	if err != nil || size < 1 || size > PostgresSchemaRunMaxBytes || strconv.Itoa(size) != command[3] {
		return AppTaskSQLCommandArgs{}, false
	}
	args.EnvKey, args.Bytes = command[1], size
	return args, true
}

// ValidAppTaskSQLCommand checks the built-in's shape: interactive, no tty,
// no shell, and a well-formed argv.
func ValidAppTaskSQLCommand(command []string, shell, interactive, tty bool) bool {
	if shell || !interactive || tty {
		return false
	}
	_, ok := ParseAppTaskSQLCommand(command)
	return ok
}
