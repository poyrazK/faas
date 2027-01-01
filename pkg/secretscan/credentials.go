package secretscan

import (
	"bytes"
	"strings"
)

// awsExampleSuffix ends the access key ids AWS's own documentation uses.
const awsExampleSuffix = "EXAMPLE"

// ScanCredentials finds every known credential format and private key in a
// file, whatever is around it: a call's argument, a comment, a login file
// that names no provider. ScanFile reports a provider's key only under a
// name that mentions the provider, which suits uploaded source, where a
// false alarm blocks a deploy; this one is for files handed to other people.
// A line with AllowSecretMarker is skipped, and so are AWS's example ids.
func ScanCredentials(path string, data []byte) []Finding {
	var out []Finding
	lineNo := 0
	for line := range bytes.SplitSeq(data, []byte{'\n'}) {
		lineNo++
		if bytes.Contains(line, allowSecretMarker) {
			continue
		}
		for _, p := range defaultPatterns {
			if p.Severity != SeverityHigh {
				continue
			}
			for _, loc := range p.Regex.FindAllIndex(line, -1) {
				if p.Provider == "aws_access" && bytes.HasSuffix(line[loc[0]:loc[1]], []byte(awsExampleSuffix)) {
					continue
				}
				out = append(out, Finding{File: path, Line: lineNo, Provider: p.Provider, Severity: p.Severity,
					Snippet: snippet(string(line), loc[0], loc[1])})
				break
			}
		}
	}
	return out
}

// CredentialText is the fixed strings, one per line (grep -F), of which any
// line ScanCredentials reports holds one.
func CredentialText() string {
	var all []string
	for _, p := range defaultPatterns {
		if p.Severity == SeverityHigh {
			all = append(all, p.Text...)
		}
	}
	return strings.Join(all, "\n")
}

// CredentialExpression is one POSIX extended regular expression (grep -E)
// that matches any line ScanCredentials may report, to find the files worth
// reading where they are.
func CredentialExpression() string {
	var all []string
	for _, p := range defaultPatterns {
		if p.Severity == SeverityHigh {
			all = append(all, p.Regex.String())
		}
	}
	return strings.Join(all, "|")
}
