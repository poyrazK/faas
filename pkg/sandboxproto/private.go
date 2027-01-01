package sandboxproto

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// PrivateHostPort is the guest-initiated port for calls to internal apps and
// to other sessions of a sandbox group (ADR-20261223130000 §2). Each stream
// starts with one PrivateDial line, then carries the connection's bytes.
const PrivateHostPort uint32 = 1045

// maxPrivateDialBytes bounds a PrivateDial line.
const maxPrivateDialBytes = 512

// privateLabelRe is one DNS label of a private name.
var privateLabelRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// PrivateDial names what a guest process dialled. It carries no session,
// account or grant: the host derives those from the VM that opened the
// stream.
type PrivateDial struct {
	// Name is the host name without its final dot, such as billing.internal,
	// billing.staging.internal or db.sandbox.internal.
	Name string `json:"name"`
	Port int    `json:"port"`
}

// Validate checks the name's form and the port. It does not decide access.
func (d PrivateDial) Validate() error {
	if _, err := ParsePrivateName(d.Name); err != nil {
		return err
	}
	if d.Port < 1 || d.Port > 65535 {
		return fmt.Errorf("invalid port %d", d.Port)
	}
	return nil
}

// PrivateName is a parsed private host name: an app in an environment, a peer
// session of the caller's group, or a service of a connector.
type PrivateName struct {
	App, Environment   string
	Peer               string
	Service, Connector string
}

// ParsePrivateName splits <app>.internal, <app>.<environment>.internal,
// <peer>.sandbox.internal and <service>.<connector>.connector.internal.
func ParsePrivateName(name string) (PrivateName, error) {
	invalid := fmt.Errorf("%q is not a private name", name)
	rest, ok := strings.CutSuffix(name, ".internal")
	if !ok {
		return PrivateName{}, invalid
	}
	labels := strings.Split(rest, ".")
	if len(labels) > 3 || slices.ContainsFunc(labels, func(l string) bool { return !privateLabelRe.MatchString(l) }) {
		return PrivateName{}, invalid
	}
	switch {
	case len(labels) == 1:
		return PrivateName{App: labels[0], Environment: api.DefaultEnvScope}, nil
	case len(labels) == 3 && labels[2] == api.SandboxConnectorLabel:
		return PrivateName{Service: labels[0], Connector: labels[1]}, nil
	case len(labels) == 3:
		return PrivateName{}, invalid
	case labels[1] == api.SandboxPrivateGroupLabel:
		return PrivateName{Peer: labels[0]}, nil
	}
	return PrivateName{App: labels[0], Environment: labels[1]}, nil
}

// ValidPrivateHosts checks the names a hosted agent run resolves
// (ADR-20261230130000 §2): apps and connectors' services, no group.
func ValidPrivateHosts(names []string) bool {
	return validPrivateDomains(names) && !slices.Contains(names, api.SandboxPrivateGroupWildcard)
}

// validPrivateDomains checks private_start's names: each a private name, or
// the group's wildcard.
func validPrivateDomains(names []string) bool {
	if len(names) == 0 || len(names) > api.SandboxPrivateAppsMax+1+api.SandboxPrivateServicesMax {
		return false
	}
	for _, n := range names {
		if n == api.SandboxPrivateGroupWildcard {
			continue
		}
		if p, err := ParsePrivateName(n); err != nil || p.Peer != "" {
			return false
		}
	}
	return true
}

// WritePrivateDial starts a stream.
func WritePrivateDial(w io.Writer, d PrivateDial) error {
	line, err := json.Marshal(d)
	if err != nil {
		return err
	}
	_, err = w.Write(append(line, '\n'))
	return err
}

// ReadPrivateDial reads a stream's first line. The caller must read the rest
// of the stream from the same reader, which may hold bytes sent after it.
func ReadPrivateDial(r *bufio.Reader) (PrivateDial, error) {
	var d PrivateDial
	line, err := r.ReadSlice('\n')
	if err != nil {
		return d, err
	}
	if len(line) > maxPrivateDialBytes {
		return d, errors.New("private dial line is too long")
	}
	if err := json.Unmarshal(line, &d); err != nil {
		return d, err
	}
	return d, d.Validate()
}
