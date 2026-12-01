package secretscan

import (
	"bytes"
	"path/filepath"
	"strings"
)

// Source expressions and prose can have high character entropy without
// containing credentials. Provider signatures still scan the complete value;
// generic entropy applies to individual tokens and quoted literals. The .env
// parser retains its existing whole-value behavior, including quoted spaces.
func matchSourceValue(file string, line int, key string, value []byte, inPEMBlock, dependencyLock bool) *Finding {
	if strings.HasPrefix(filepath.Base(file), ".env") {
		return matchValue(file, line, key, value, inPEMBlock)
	}
	// Suppress only entropy here; explicit provider and PEM patterns still run.
	if f := matchValue(file, line, key, value, true); f != nil {
		return f
	}
	if inPEMBlock {
		return nil
	}
	if dependencyLock && key == "integrity" && isIntegrityDigest(value) {
		return nil
	}
	value = bytes.TrimSpace(value)
	if sourceEntropyToken(value) {
		if isSRIToken(value) {
			return nil
		}
		return matchValue(file, line, key, value, false)
	}
	for pos := 0; pos < len(value); pos++ {
		quote := value[pos]
		if quote != '"' && quote != '\'' && quote != '`' {
			continue
		}
		start := pos + 1
		for pos++; pos < len(value); pos++ {
			if value[pos] == '\\' {
				pos++
				continue
			}
			if value[pos] != quote {
				continue
			}
			literal := value[start:pos]
			if sourceEntropyToken(literal) && !isSRIToken(literal) {
				if f := matchValue(file, line, key, literal, false); f != nil {
					return f
				}
			}
			break
		}
	}
	return nil
}

func sourceEntropyToken(value []byte) bool {
	if len(value) < entropyMinLen {
		return false
	}
	// A shell-expanded base followed by a path is an expression, such as
	// "$BASE/process/thumbnail?max=64", rather than a credential literal.
	if slash := bytes.IndexByte(value, '/'); slash > 1 && value[0] == '$' && isKeyShaped(value[1:slash]) {
		return false
	}
	// A markup tag (`</DropdownMenuPrimitive.CheckboxItem>`) or a property
	// path (`STORAGE_CONFIG.maxImagesPerListing`) is code. Redacting either
	// line broke the customer's build (compose deploy, 2026-12-01).
	if value[0] == '<' && value[len(value)-1] == '>' {
		return false
	}
	if isPropertyPath(value) {
		return false
	}
	for _, c := range value {
		if c <= ' ' || c >= 127 {
			return false
		}
		switch c {
		case '{', '}', '[', ']', '(', ')', ';', ',', ':', '"', '\'', '`', '\\':
			return false
		}
	}
	return true
}

// isPropertyPath reports a dotted chain of at least two identifiers made of
// letters, '_' and '$' only. Digits are excluded so a dotted token such as a
// JWT still reaches the entropy check.
func isPropertyPath(value []byte) bool {
	segments := bytes.Split(value, []byte{'.'})
	if len(segments) < 2 {
		return false
	}
	for _, segment := range segments {
		if len(segment) == 0 {
			return false
		}
		for _, c := range segment {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || c == '$') {
				return false
			}
		}
	}
	return true
}
