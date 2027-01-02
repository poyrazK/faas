package api

import (
	"bytes"
	"strings"
)

// JSONHasNUL reports whether raw JSON carries a NUL character (\u0000) in a
// string or key. PostgreSQL's jsonb cannot store one, so such a document is
// the caller's mistake and not a capacity problem (prod hunt r202).
func JSONHasNUL(raw []byte) bool {
	for {
		i := bytes.IndexByte(raw, '\\')
		if i < 0 || i+1 >= len(raw) {
			return false
		}
		if raw[i+1] == 'u' && bytes.HasPrefix(raw[i+2:], []byte("0000")) {
			return true
		}
		// Skip the escaped character, so an escaped backslash before u0000
		// is not read as one.
		raw = raw[i+2:]
	}
}

// ErrNULValue refuses a value with a NUL byte. field names it for the
// customer.
func ErrNULValue(field string) *Problem {
	return ErrValidation(field + " must not contain a NUL (zero) byte")
}

// ValidateArgvNUL refuses an argument with a NUL byte: no process can be
// given one.
func ValidateArgvNUL(field string, argv []string) *Problem {
	for _, arg := range argv {
		if strings.IndexByte(arg, 0) >= 0 {
			return ErrNULValue(field)
		}
	}
	return nil
}
