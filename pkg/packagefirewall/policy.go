// Package packagefirewall decides which npm and PyPI packages a VM may
// install (ADR-20270101150000). It reads the requests package managers make
// to the public registries, hides versions a policy refuses from a package's
// index, and checks each file again when it is downloaded, since an install
// from a lockfile never asks for the index.
package packagefirewall

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Ecosystem is a package registry family.
type Ecosystem string

// The ecosystems the firewall reads.
const (
	NPM  Ecosystem = "npm"
	PyPI Ecosystem = "pypi"
)

// Mode is what happens to a package on the malware list.
type Mode string

// Modes. Report records what Block would have refused.
const (
	Off    Mode = "off"
	Report Mode = "report"
	Block  Mode = "block"
)

// refMaxBytes bounds one package reference.
const refMaxBytes = 300

// Policy is one VM's package rules.
type Policy struct {
	// Malware is what happens to packages on the malware list.
	Malware Mode `json:"malware"`
	// MinAgeDays refuses versions published less than this many days ago,
	// and versions whose age cannot be told. 0 is no age rule.
	MinAgeDays int `json:"min_age_days,omitempty"`
	// AgeExempt are packages the age rule skips: "npm:name",
	// "npm:name@version", "pypi:name" or "pypi:name@version".
	AgeExempt []string `json:"age_exempt,omitempty"`
	// Deny are packages refused whatever their age, in the same form.
	Deny []string `json:"deny,omitempty"`
}

type refSet map[string]map[string]bool // ecosystem and name -> versions; "" is every version

func pkgKey(eco Ecosystem, name string) string { return string(eco) + ":" + name }

func (s refSet) has(eco Ecosystem, name, version string) bool {
	v, ok := s[pkgKey(eco, name)]
	return ok && (v[""] || version != "" && v[normalizeVersion(eco, version)])
}

func parseRefs(field string, refs []string) (refSet, error) {
	if len(refs) > api.SandboxPackageRefsMax {
		return nil, fmt.Errorf("%s: at most %d packages", field, api.SandboxPackageRefsMax)
	}
	out := refSet{}
	for _, ref := range refs {
		eco, name, version, err := ParseRef(ref)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", field, err)
		}
		k := pkgKey(eco, name)
		if out[k] == nil {
			out[k] = map[string]bool{}
		}
		out[k][normalizeVersion(eco, version)] = true
	}
	return out, nil
}

// ParseRef reads "npm:name", "npm:@scope/name@version" or "pypi:name@version".
func ParseRef(ref string) (eco Ecosystem, name, version string, err error) {
	bad := fmt.Errorf("%q is not npm:<name>[@<version>] or pypi:<name>[@<version>]", ref)
	prefix, rest, ok := strings.Cut(ref, ":")
	if !ok || len(ref) > refMaxBytes {
		return "", "", "", bad
	}
	eco, name = Ecosystem(prefix), rest
	if i := strings.LastIndexByte(rest, '@'); i > 0 {
		name, version = rest[:i], rest[i+1:]
		if !wholeVersion(eco, version) {
			return "", "", "", fmt.Errorf("%q: %q is not one whole version, such as 1.2.3", ref, version)
		}
	}
	switch eco {
	case NPM:
		ok = validNPMName(name)
	case PyPI:
		name = normalizePyPIName(name)
		ok = validPyPIName(name)
	default:
		ok = false
	}
	if !ok {
		return "", "", "", bad
	}
	return eco, name, version, nil
}

// Validate checks p.
func (p Policy) Validate() error {
	_, err := p.compile()
	return err
}

type compiled struct {
	malware Mode
	minAge  time.Duration
	exempt  refSet
	deny    refSet
}

func (p Policy) compile() (*compiled, error) {
	c := &compiled{malware: p.Malware, minAge: time.Duration(p.MinAgeDays) * 24 * time.Hour}
	switch p.Malware {
	case Off, Report, Block:
	default:
		return nil, errors.New("malware is off, report or block")
	}
	if p.MinAgeDays < 0 || p.MinAgeDays > api.SandboxPackageMinAgeDaysMax {
		return nil, fmt.Errorf("min_age_days is 0 to %d", api.SandboxPackageMinAgeDaysMax)
	}
	var err error
	if c.exempt, err = parseRefs("age_exempt", p.AgeExempt); err != nil {
		return nil, err
	}
	if c.deny, err = parseRefs("deny", p.Deny); err != nil {
		return nil, err
	}
	return c, nil
}
