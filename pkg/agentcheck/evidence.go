package agentcheck

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"regexp"
	"time"

	"github.com/onebox-faas/faas/pkg/behaviorcompare"
)

// Pins are supplied by the rollout service. CI compares the exact source
// commit before binding a rehearsal to this deployment and route pair.
type Pins struct {
	Account           string `json:"account_id"`
	App               string `json:"app_id"`
	Deployment        string `json:"deployment_id"`
	Build             string `json:"build_id"`
	Commit            string `json:"commit_sha"`
	Prompt            string `json:"prompt_id"`
	Version           int    `json:"prompt_version"`
	Control           string `json:"control_route"`
	ControlRevision   int64  `json:"control_revision_us"`
	Candidate         string `json:"candidate_route"`
	CandidateRevision int64  `json:"candidate_revision_us"`
	Task              string `json:"task_type"`
	Success           string `json:"success_rule"`
}
type Digests struct {
	Fixture  string `json:"fixture_sha256"`
	Contract string `json:"contract_sha256"`
	Recipe   string `json:"recipe_sha256"`
}
type Policy struct {
	PublicKey []byte `json:"public_key"`
	Digests
}
type Evidence struct {
	Pins
	Digests
	Run      string    `json:"run"`
	Baseline string    `json:"baseline_commit"`
	Finished time.Time `json:"finished_at"`
}
type revision struct {
	Commit string `json:"commit"`
}
type trial struct {
	Engine   string                    `json:"engine"`
	Status   string                    `json:"status"`
	Error    string                    `json:"error"`
	Cleanup  string                    `json:"cleanup_error"`
	Behavior *behaviorcompare.Evidence `json:"behavior"`
}
type rehearsal struct {
	Version       int       `json:"version"`
	ID            string    `json:"id"`
	Status        string    `json:"status"`
	Error         string    `json:"error"`
	Cleanup       string    `json:"cleanup_error"`
	Recipe        string    `json:"recipe_sha256"`
	Finished      time.Time `json:"finished_at"`
	Baseline      revision  `json:"baseline"`
	Candidate     revision  `json:"candidate"`
	BaseRuns      []trial   `json:"baseline_runs"`
	CandidateRuns []trial   `json:"candidate_runs"`
}

const domain = "gregale/agent-check/v1:"
const LaunchAge = 24 * time.Hour
const PromotionAge = 16 * 24 * time.Hour

var sha = regexp.MustCompile("^[a-f0-9]{64}$")
var commit = regexp.MustCompile("^([a-f0-9]{40}|[a-f0-9]{64})$")
var runID = regexp.MustCompile("^[A-Za-z0-9_-]{1,128}$")
var ErrReceipt = errors.New("invalid agent rehearsal signature or result")
var ErrExpired = errors.New("agent rehearsal expired")
var ErrSuite = errors.New("agent fixture, observer or recipe changed")
var ErrBuild = errors.New("agent deployment, build or source commit changed")
var ErrPrompt = errors.New("agent prompt changed")
var ErrRoutes = errors.New("agent route or revision changed")
var ErrScope = errors.New("agent app, task or success rule changed")

func (d Digests) valid() bool {
	return sha.MatchString(d.Recipe) && sha.MatchString(d.Contract) && sha.MatchString(d.Fixture)
}
func (t trial) passed() bool {
	return t.Status == "passed" && t.Engine == "simulated" && t.Error == "" && t.Cleanup == ""
}

// Sign only a complete comparison from a trusted CI job. The private key
// must never be mounted in the job running application commands.
func Sign(report []byte, p Pins, seed []byte, now time.Time) (string, error) {
	var r rehearsal
	if len(seed) != ed25519.SeedSize || json.Unmarshal(report, &r) != nil || r.Version != 1 || r.Status != "passed" ||
		r.Error != "" || r.Cleanup != "" || !runID.MatchString(r.ID) || !commit.MatchString(r.Baseline.Commit) ||
		len(r.BaseRuns) == 0 || len(r.BaseRuns) != len(r.CandidateRuns) {
		return "", ErrReceipt
	}
	if !commit.MatchString(p.Commit) || p.Commit != r.Candidate.Commit || p.Build == "" {
		return "", ErrBuild
	}
	if r.Finished.After(now) || now.Sub(r.Finished) > LaunchAge {
		return "", ErrExpired
	}
	e := Evidence{Pins: p, Run: r.ID, Finished: r.Finished, Baseline: r.Baseline.Commit}
	for i, a := range r.BaseRuns {
		b := r.CandidateRuns[i]
		if !a.passed() || !b.passed() {
			return "", ErrReceipt
		}
		cmp := behaviorcompare.Compare(a.Behavior, b.Behavior)
		if cmp == nil || cmp.Status != "passed" || len(cmp.Changes) != 1 || cmp.Changes[0].Key != "agent.check" ||
			string(cmp.Changes[0].After) != `"passed"` {
			return "", ErrReceipt
		}
		digests := Digests{cmp.FixtureSHA256, cmp.ContractSHA256, r.Recipe}
		if !digests.valid() || i > 0 && e.Digests != digests {
			return "", ErrSuite
		}
		e.Digests = digests
	}
	body, err := json.Marshal(e)
	if err != nil {
		return "", err
	}
	sig := ed25519.Sign(ed25519.NewKeyFromSeed(seed), append([]byte(domain), body...))
	return base64.RawURLEncoding.EncodeToString(append(sig, body...)), nil
}

func Verify(token string, policy Policy, p Pins, now time.Time, maxAge time.Duration) (Evidence, error) {
	var e Evidence
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(raw) <= ed25519.SignatureSize || len(policy.PublicKey) != ed25519.PublicKeySize {
		return e, ErrReceipt
	}
	sig, body := raw[:ed25519.SignatureSize], raw[ed25519.SignatureSize:]
	if !ed25519.Verify(policy.PublicKey, append([]byte(domain), body...), sig) || json.Unmarshal(body, &e) != nil || !runID.MatchString(e.Run) || !commit.MatchString(e.Baseline) {
		return Evidence{}, ErrReceipt
	}
	switch {
	case e.Finished.After(now) || now.Sub(e.Finished) > maxAge:
		return Evidence{}, ErrExpired
	case !policy.Digests.valid() || e.Digests != policy.Digests:
		return Evidence{}, ErrSuite
	case e.Account != p.Account || e.App != p.App || e.Task != p.Task || e.Success != p.Success:
		return Evidence{}, ErrScope
	case !commit.MatchString(p.Commit) || p.Build == "" || e.Commit != p.Commit || e.Build != p.Build || e.Deployment != p.Deployment:
		return Evidence{}, ErrBuild
	case e.Prompt != p.Prompt || e.Version != p.Version:
		return Evidence{}, ErrPrompt
	case e.Control != p.Control || e.Candidate != p.Candidate || e.ControlRevision != p.ControlRevision || e.CandidateRevision != p.CandidateRevision:
		return Evidence{}, ErrRoutes
	}
	return e, nil
}
