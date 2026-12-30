package secretscan

import (
	"os/exec"
	"strings"
	"testing"
)

// credentialSamples is one value per High pattern, assembled so this file
// holds none.
var credentialSamples = map[string]string{
	"gregale_deploy_token": "fp" + "_deploy_" + strings.Repeat("0a", 24),
	"stripe_live":          "sk_" + "live_" + strings.Repeat("aB3", 8),
	"github_pat":           "gho" + "_" + strings.Repeat("aB3", 12),
	"aws_access":           "AKIA" + strings.Repeat("Q7", 8),
	"openai":               "sk-" + strings.Repeat("aB3", 8) + "T3Blbk" + "FJ" + strings.Repeat("aB3", 8),
	"anthropic":            "sk-" + "ant-" + strings.Repeat("aB3-", 9),
	"google_api":           "AIza" + strings.Repeat("a-B_3", 7),
	"private_key_block":    "-----BEGIN " + "OPENSSH PRIVATE KEY-----",
}

func TestScanCredentialsFindsEachFormatWhateverSurroundsIt(t *testing.T) {
	for _, p := range defaultPatterns {
		if p.Severity != SeverityHigh {
			continue
		}
		sample := credentialSamples[p.Provider]
		for _, line := range []string{sample, "# " + sample, `client = Client(token="` + sample + `")`, "https://x:" + sample + "@example.com/r"} {
			got := ScanCredentials("a", []byte("first\n"+line+"\r\nlast"))
			if len(got) != 1 || got[0].Provider != p.Provider || got[0].Line != 2 || strings.Contains(got[0].Snippet, sample) {
				t.Errorf("%s in %q: %+v", p.Provider, line, got)
			}
		}
	}
}

func TestScanCredentialsPasses(t *testing.T) {
	for name, line := range map[string]string{
		"the allow marker":   credentialSamples["openai"] + " # " + AllowSecretMarker,
		"AWS's example id":   "AWS_ACCESS_KEY_ID=AKIA" + "IOSFODNN7EXAMPLE",
		"a Stripe test key":  "sk_" + "test_" + strings.Repeat("aB3", 8),
		"a random long text": strings.Repeat("q8Zr", 16),
		"nothing":            "",
	} {
		if got := ScanCredentials("a", []byte(line)); len(got) != 0 {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// The search in a sandbox must list every file ScanCredentials would report.
func TestCredentialSearchTakesEverySample(t *testing.T) {
	grep, err := exec.LookPath("grep")
	if err != nil {
		t.Skip("no grep")
	}
	for provider, sample := range credentialSamples {
		for flag, pattern := range map[string]string{"-F": CredentialText(), "-E": CredentialExpression()} {
			for text, want := range map[string]int{"x " + sample + "\n": 0, "nothing here\n": 1} {
				cmd := exec.Command(grep, "-q", flag, "-e", pattern)
				cmd.Stdin = strings.NewReader(text)
				_ = cmd.Run()
				if got := cmd.ProcessState.ExitCode(); got != want {
					t.Errorf("%s: grep %s on %q exits %d, want %d", provider, flag, text, got, want)
				}
			}
		}
	}
}
