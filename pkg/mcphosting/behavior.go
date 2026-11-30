package mcphosting

// ADR-20261129075023: behavior checks for sold MCP servers. A listing
// carries example calls with expected results; the deploy gate runs them
// against every production candidate, read-only tools only.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

// Behavior check result statuses.
const (
	BehaviorPassed = "passed"
	BehaviorFailed = "failed"
)

// BehaviorResult is one check's outcome. It never quotes what the server
// returned: Path names where a result differed, not the value.
type BehaviorResult struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Target string `json:"target,omitempty"`
	Status string `json:"status"`
	Code   string `json:"code,omitempty"`
	Path   string `json:"path,omitempty"`
}

// BehaviorReport is a run of a listing's behavior checks.
type BehaviorReport struct {
	ChecksSHA256 string           `json:"checks_sha256"`
	Passed       int              `json:"passed"`
	Failed       int              `json:"failed"`
	Results      []BehaviorResult `json:"results"`
}

// LoadBehaviorChecks parses a listing's behavior checks: the fixtures format
// with at most api.MCPBehaviorChecksMax cases in api.MCPBehaviorChecksMaxBytes.
// It returns the suite with every comparison's match explicit (subset unless
// the case says exact), its canonical JSON and that JSON's SHA-256.
func LoadBehaviorChecks(raw []byte) (SmokeSuite, json.RawMessage, string, error) {
	if len(raw) > api.MCPBehaviorChecksMaxBytes {
		return SmokeSuite{}, nil, "", fmt.Errorf("behavior checks take %d bytes; at most %d", len(raw), api.MCPBehaviorChecksMaxBytes)
	}
	suite, err := LoadSmokeSuite(bytes.NewReader(raw))
	if err != nil {
		return SmokeSuite{}, nil, "", err
	}
	if len(suite.Cases) > api.MCPBehaviorChecksMax {
		return SmokeSuite{}, nil, "", fmt.Errorf("at most %d behavior checks", api.MCPBehaviorChecksMax)
	}
	for i := range suite.Cases {
		if len(suite.Cases[i].ExpectedResult) > 0 && suite.Cases[i].Match == "" {
			suite.Cases[i].Match = MatchSubset
		}
	}
	canonical, err := json.Marshal(suite)
	if err != nil {
		return SmokeSuite{}, nil, "", err
	}
	if len(canonical) > api.MCPBehaviorChecksMaxBytes {
		return SmokeSuite{}, nil, "", fmt.Errorf("behavior checks take %d bytes; at most %d", len(canonical), api.MCPBehaviorChecksMaxBytes)
	}
	sum := sha256.Sum256(canonical)
	return suite, canonical, hex.EncodeToString(sum[:]), nil
}

// CheckBehaviorAgainstContract refuses checks the deploy gate must never
// run or could never pass: a tool case whose tool the contract lacks or does
// not declare readOnlyHint: true, or a prompt case for a prompt it lacks.
func CheckBehaviorAgainstContract(suite SmokeSuite, contract Contract) error {
	for _, c := range suite.Cases {
		switch c.Kind {
		case "tool":
			i := slices.IndexFunc(contract.Tools, func(t Tool) bool { return t.Name == c.Target })
			if i < 0 {
				return fmt.Errorf("check %q calls tool %q, which the listing's tools do not include", c.Name, c.Target)
			}
			if !declaresReadOnly(contract.Tools[i].Annotations) {
				return fmt.Errorf("check %q calls tool %q, which does not declare readOnlyHint: true; production deploys run only read-only tools", c.Name, c.Target)
			}
		case "auth":
			// The gate reaches the candidate through a session whose
			// challenge the gateway lets past its own auth, so a missing
			// credential would never be refused there.
			return fmt.Errorf("check %q is an auth check; production deploys cannot check gateway auth, so behavior checks hold tool, resource and prompt calls only", c.Name)
		case "prompt":
			if !slices.ContainsFunc(contract.Prompts, func(p Prompt) bool { return p.Name == c.Target }) {
				return fmt.Errorf("check %q gets prompt %q, which the listing's prompts do not include", c.Name, c.Target)
			}
		}
	}
	return nil
}

// ErrBehaviorChecksInvalid wraps a suite that no longer validates.
var ErrBehaviorChecksInvalid = errors.New("stored behavior checks are invalid")

// RunBehaviorChecks runs each check once against client, whose catalog is
// catalog. A tool case runs only when the catalog's tool declares
// readOnlyHint: true. Checks left when ctx ends are failed as not run.
func RunBehaviorChecks(ctx context.Context, client *Client, catalog Catalog, suite SmokeSuite) (BehaviorReport, error) {
	if err := suite.Validate(); err != nil {
		return BehaviorReport{}, fmt.Errorf("%w: %w", ErrBehaviorChecksInvalid, err)
	}
	report := BehaviorReport{Results: make([]BehaviorResult, 0, len(suite.Cases))}
	for _, c := range suite.Cases {
		result := BehaviorResult{Name: c.Name, Kind: c.Kind, Target: truncateUTF8(c.Target, behaviorTargetMaxBytes), Status: BehaviorPassed}
		result.Code, result.Path = runBehaviorCase(ctx, client, catalog, c)
		result.Path = truncateUTF8(result.Path, behaviorTargetMaxBytes)
		if result.Code != "" {
			result.Status = BehaviorFailed
			report.Failed++
		} else {
			report.Passed++
		}
		report.Results = append(report.Results, result)
	}
	return report, nil
}

func runBehaviorCase(ctx context.Context, client *Client, catalog Catalog, c SmokeCase) (string, string) {
	if ctx.Err() != nil {
		return CaseNotRun, ""
	}
	if c.Kind == "tool" {
		i := slices.IndexFunc(catalog.Tools, func(t Tool) bool { return t.Name == c.Target })
		if i < 0 {
			return CaseToolNotFound, ""
		}
		if !declaresReadOnly(catalog.Tools[i].Annotations) {
			return CaseToolNotReadOnly, ""
		}
	}
	caseCtx, cancel := context.WithTimeout(ctx, api.MCPBehaviorCaseTimeout)
	defer cancel()
	code, path := evalSmokeCase(caseCtx, client, catalog, c, true)
	if code != "" && caseCtx.Err() != nil {
		return CaseTimeout, ""
	}
	return code, path
}

// behaviorTargetMaxBytes bounds a result's target (a resource URI may be
// 16 KiB) so a stored run stays small.
const behaviorTargetMaxBytes = 256

func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}
