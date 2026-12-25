package sandboxproto

import (
	"bytes"
	"strings"
	"testing"
)

// The longest audience must fit the one line vmmd reads, whatever its
// characters: < > and & would each take six bytes if they were escaped.
func TestCLIRequestLongestAudienceFitsOneLine(t *testing.T) {
	for _, char := range []string{"a", "<", ">", "&", "'"} {
		req := CLIRequest{Command: CLIIdentityToken, Audience: strings.Repeat(char, CLIMaxAudienceBytes)}
		var line bytes.Buffer
		if err := WriteCLIRequest(&line, req); err != nil {
			t.Fatal(err)
		}
		if got, err := ReadCLIRequest(&line); err != nil || got != req {
			t.Errorf("audience of %q: read back %d bytes, %v", char, len(got.Audience), err)
		}
	}
}

func TestCLIRequestRefusesBadAudiences(t *testing.T) {
	for _, audience := range []string{"", "a b", "a\n", `a"b`, `a\b`, "é", strings.Repeat("a", CLIMaxAudienceBytes+1)} {
		if (CLIRequest{Command: CLIIdentityToken, Audience: audience}).Validate() == nil {
			t.Errorf("accepted audience %q", audience)
		}
	}
}
