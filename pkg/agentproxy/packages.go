package agentproxy

// adr: 20270101150000 — the session's package rules, applied to the
// connections the proxy terminates for the package registries.

import (
	"context"
	"crypto/x509"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/packagefirewall"
)

// PackageLogMessage is the message of the log line for each package the
// rules acted on.
const PackageLogMessage = "agent_egress_package"

// packageCheckKey carries a request's check of its response.
type packageCheckKey struct{}

// newPackageRules is the firewall for policy, nil without one. The guest
// trusts ca only for the hosts it names, so one that leaves a registry out
// would break every install.
func newPackageRules(policy *packagefirewall.Policy, ca *x509.Certificate, now func() time.Time) (*packagefirewall.Firewall, error) {
	if policy == nil {
		return nil, nil
	}
	for _, h := range packagefirewall.Hosts() {
		if !permits(ca, h) {
			return nil, fmt.Errorf("%w: package rules need a CA for %s", ErrBadBroker, h)
		}
	}
	f, err := packagefirewall.New(*policy, now)
	if err != nil {
		return nil, fmt.Errorf("%w: packages: %w", ErrBadBroker, err)
	}
	return f, nil
}

func permits(ca *x509.Certificate, host string) bool {
	if len(ca.PermittedDNSDomains) == 0 {
		return true
	}
	for _, d := range ca.PermittedDNSDomains {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return false
}

// packageRules are reg's package rules for one connection, or nil; stopped
// is called for each request they refuse.
func (p *Proxy) packageRules(ctx context.Context, reg Registration, stopped func()) *packagefirewall.Firewall {
	if !reg.Broker.packages.Active() {
		return nil
	}
	env := packagefirewall.Env{Budget: p.PackageMemory, Account: reg.AccountID}
	env.List = func() *packagefirewall.List {
		var list *packagefirewall.List
		if p.Malware != nil {
			list = p.Malware()
		}
		if list == nil && p.Metrics != nil {
			p.Metrics.unlisted.Inc()
		}
		return list
	}
	env.OnHit = func(e packagefirewall.Event) {
		action := "reported"
		switch {
		case e.Hidden:
			action = "hidden"
		case e.Blocked:
			action = "blocked"
			stopped()
		}
		if p.Metrics != nil {
			p.Metrics.packages.WithLabelValues(string(e.Ecosystem), action, string(e.Reason)).Inc()
		}
		if p.ConnLog != nil {
			p.ConnLog.LogAttrs(ctx, slog.LevelInfo, PackageLogMessage, slog.String("action", action), slog.String("reason", string(e.Reason)),
				slog.String("ecosystem", string(e.Ecosystem)), slog.String("package", e.Package), slog.String("version", e.Version),
				slog.String("advisory", e.Advisory), slog.String("account_id", reg.AccountID), slog.String("sandbox_id", reg.SandboxID))
		}
	}
	return reg.Broker.packages.With(env)
}

// RegisterMalwareMetrics registers the malware list's size and age on reg.
// An age of 0 is a list never loaded.
func RegisterMalwareMetrics(reg prometheus.Registerer, list func() *packagefirewall.List) {
	reg.MustRegister(
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "agent_egress_malware_list_packages",
			Help: "Packages on the malware list the package rules use."}, func() float64 { return float64(list().Len()) }),
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "agent_egress_malware_list_updated_timestamp_seconds",
			Help: "When the malware list last matched its source; 0 before one is loaded."}, func() float64 {
			if l := list(); l != nil {
				return float64(l.Updated.Unix())
			}
			return 0
		}))
}
