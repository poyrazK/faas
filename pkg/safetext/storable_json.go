package safetext

import (
	"errors"
	"strconv"
	"unicode/utf16"
	"unicode/utf8"
)

// StorableJSON reports why raw, already valid JSON, cannot be written to a
// jsonb column. JSON allows any escape in a string; jsonb decodes them, and
// refuses \u0000 (SQLSTATE 22P05) and half of a surrogate pair (22P02), and
// Go's decoder does not check that raw is UTF-8.
func StorableJSON(raw []byte) error {
	if !utf8.Valid(raw) {
		return errors.New("is not valid UTF-8")
	}
	// Backslashes appear only inside strings.
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' {
			continue
		}
		i++
		unit, ok := unicodeEscape(raw, i)
		if !ok {
			continue
		}
		i += 4
		switch {
		case unit == 0:
			return errors.New(`holds a NUL character (\u0000)`)
		case !utf16.IsSurrogate(unit):
			continue
		}
		if i+1 < len(raw) && raw[i+1] == '\\' {
			if low, ok := unicodeEscape(raw, i+2); ok && utf16.DecodeRune(unit, low) != utf8.RuneError {
				i += 6
				continue
			}
		}
		return errors.New("holds half of a surrogate pair")
	}
	return nil
}

// unicodeEscape reads the uXXXX that starts at raw[i].
func unicodeEscape(raw []byte, i int) (rune, bool) {
	if i+5 > len(raw) || raw[i] != 'u' {
		return 0, false
	}
	unit, err := strconv.ParseUint(string(raw[i+1:i+5]), 16, 16)
	return rune(unit), err == nil
}
