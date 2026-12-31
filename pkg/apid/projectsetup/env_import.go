package projectsetup

import (
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/secretscan"
)

// Reasons a Compose environment value is not imported
// (ADR-20261023085230). They are names for clients, never values.
const (
	EnvSkipNotOptedIn = "not_opted_in"
	// EnvSkipNotAnnotated is EnvSkipNotOptedIn for a Kubernetes workload,
	// which opts in with its gregale.dev/env-import annotation
	// (ADR-20261029093621 §5).
	EnvSkipNotAnnotated = "not_annotated"
	// EnvSkipSecretRef is a key a Kubernetes manifest takes from a Secret.
	EnvSkipSecretRef      = "secret_ref"
	EnvSkipSecret         = "secret"
	EnvSkipServiceAddress = "service_address"
	EnvSkipLocalAddress   = "local_address"
	EnvSkipInterpolated   = "interpolated"
	EnvSkipHostValue      = "host_value"
	EnvSkipEmpty          = "empty"
	EnvSkipInvalid        = "invalid"
)

// EnvImport is one service's import decision: the values to write and, for
// each other key, why it is not imported. Reserved lists the GREGALE_* and
// FAAS_* keys the service sets that Gregale sets itself, so their Compose
// values are never used; the plan says so. Rewritten maps a key whose Compose
// value called another project service over HTTP to the Docker host it named
// (ADR-20261026181020); its value in Values is the Gregale address.
// Plaintext marks rewritten keys whose https or wss value imports as the
// plaintext address because private service HTTPS is off (ADR-20261029230000).
type EnvImport struct {
	Values    map[string]string
	Skipped   map[string]string
	Reserved  []string
	Rewritten map[string]string
	Plaintext map[string]bool
}

// secretKeyParts are `_`-separated key parts that name a credential.
var secretKeyParts = []string{
	"SECRET", "SECRETS", "TOKEN", "TOKENS", "PASSWORD", "PASSWORDS", "PASSWD", "PASS", "PWD",
	"KEY", "KEYS", "APIKEY", "PRIVATE", "CREDENTIAL", "CREDENTIALS", "AUTH", "DSN", "SALT", "CERT",
}

var localHosts = []string{"localhost", "127.0.0.1", "0.0.0.0", "::1", "host.docker.internal", "gateway.docker.internal"}

// PlanEnvImport decides, for one Compose service, which plain values may be
// imported. Without the project's opt-in every importable value is reported
// as EnvSkipNotOptedIn, so the plan can say how to import it. callable names
// the project services this deploy runs; an HTTP value that calls one of
// them by its Docker host is imported as that service's Gregale address.
// privateHTTPS is the private-service-https capability: without it an https
// or wss value imports as the plaintext service address, which answers, not
// as https://<service>.internal, which does not (ADR-20261029230000).
func PlanEnvImport(env reposcan.ComposeEnv, service string, callable []string, limits api.Limits, privateHTTPS bool) EnvImport {
	out := EnvImport{Values: map[string]string{}, Skipped: map[string]string{}, Rewritten: map[string]string{}, Plaintext: map[string]bool{}}
	services := make([]string, 0, len(env.Services))
	for name := range env.Services {
		services = append(services, strings.ToLower(name))
	}
	for key, value := range env.Services[service] {
		if PlatformOwnedEnvKey(key) {
			// PORT follows the service's port, which a Compose file
			// usually repeats; other platform keys are worth a note.
			if key != "PORT" {
				out.Reserved = append(out.Reserved, key)
			}
			continue
		}
		interpolated := value != nil && strings.Contains(*value, "$")
		if interpolated && !env.Kubernetes[service] {
			if literal, ok := composeLiteral(*value); ok {
				value, interpolated = &literal, false
			}
		}
		if value != nil {
			if rewritten, host, ok := rewriteServiceAddress(*value, callable, privateHTTPS); ok {
				if !privateHTTPS && secureScheme(*value) {
					out.Plaintext[key] = true
				}
				value = &rewritten
				out.Rewritten[key] = host
			} else if rewritten, host, ok := rewriteBareServiceAddress(*value, callable, env.Mesh); ok {
				value = &rewritten
				out.Rewritten[key] = host
			}
		}
		reason := envSkipReason(key, value, services, limits, interpolated)
		// A Compose value that calls a sibling service imports without the
		// opt-in (ADR-20261104221217): it is the address Gregale gives that
		// service, never a credential, and without it the service called a
		// Docker host that does not resolve here.
		siblingAddress := out.Rewritten[key] != "" && !env.Kubernetes[service]
		if reason == "" && !siblingAddress && !env.OptedIn(service) {
			reason = EnvSkipNotOptedIn
			if env.Kubernetes[service] {
				reason = EnvSkipNotAnnotated
			}
		}
		if reason != "" {
			out.Skipped[key] = reason
			delete(out.Rewritten, key)
			delete(out.Plaintext, key)
			continue
		}
		out.Values[key] = *value
	}
	for _, key := range env.SecretRefs[service] {
		if !PlatformProvidedEnvKey(key) {
			out.Skipped[key] = EnvSkipSecretRef
		}
	}
	slices.Sort(out.Reserved)
	return out
}

// ReservedEnvNotes is the plan note for a workload whose environment sets
// keys Gregale sets itself, whose values are not used. Without it the values
// vanished: the plan neither imported them nor listed them as unset. A
// Kubernetes workload's keys come from its container env:, a Compose
// service's from environment:.
func ReservedEnvNotes(service string, plan EnvImport, kubernetes bool) []string {
	if len(plan.Reserved) == 0 {
		return nil
	}
	section, source := "environment:", "Compose"
	if kubernetes {
		section, source = "env:", "manifest"
	}
	return []string{fmt.Sprintf("%s: %s in %s %s set by Gregale; the %s %s not used",
		service, strings.Join(plan.Reserved, ", "), section, pluralVerb(len(plan.Reserved), "is", "are"),
		source, pluralVerb(len(plan.Reserved), "value is", "values are"))}
}

func pluralVerb(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// RewrittenEnvNotes are the plan notes for imported keys whose Compose value
// was rewritten from a Docker host to a Gregale service address, so a
// reviewer sees the change before apply. They name the hosts only: the plan
// never shows a value, whose path or query is the developer's.
func RewrittenEnvNotes(service string, imported []string, plan EnvImport) []string {
	var notes []string
	for _, key := range imported {
		if host, ok := plan.Rewritten[key]; ok {
			address, scheme := rewrittenAddress(plan.Values[key])
			if address == "" {
				continue
			}
			note := fmt.Sprintf("%s: %s calls %s; imported with %s as its address", service, key, host, address)
			if plan.Plaintext[key] && scheme != "" {
				note += " over " + scheme + ", because private service HTTPS is not enabled on this installation"
			}
			notes = append(notes, note)
		}
	}
	slices.Sort(notes)
	return notes
}

// rewrittenAddress is the host[:port] an imported value now calls, and its
// URL scheme if it has one. A bare host:port (gRPC *_ADDR values) parses as
// a URL whose "scheme" is the host and whose Host is empty, which left the
// dry-run note reading "imported with  as its address".
func rewrittenAddress(value string) (address, scheme string) {
	value = strings.TrimSpace(value)
	if parsed, err := url.Parse(value); err == nil && parsed.Host != "" {
		return parsed.Host, parsed.Scheme
	}
	if host, port, err := net.SplitHostPort(value); err == nil && host != "" {
		return net.JoinHostPort(host, port), ""
	}
	return "", ""
}

// secureScheme reports an https or wss URL.
func secureScheme(value string) bool {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil {
		return false
	}
	scheme := strings.ToLower(parsed.Scheme)
	return scheme == "https" || scheme == "wss"
}

// rewriteServiceAddress turns a Compose value that calls a project service
// over HTTP by its Docker host, `http://billing:8080/v1`, into the address
// that service answers on Gregale, `http://billing.svc.gregale:10081/v1`
// (ADR-20261026181020). The HTTP service mesh forwards to the service's
// serving port on every node, so the Docker port is dropped; HTTPS and
// secure WebSocket values use the private TLS alias where private service
// HTTPS is enabled, and the plaintext address where it is not. Values with
// credentials, other schemes, and hosts that are not project services stay
// as they are.
func rewriteServiceAddress(value string, callable []string, privateHTTPS bool) (rewritten, host string, ok bool) {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil || parsed.User != nil || parsed.Hostname() == "" || parsed.Opaque != "" {
		return "", "", false
	}
	host = parsed.Hostname()
	if !slices.ContainsFunc(callable, func(name string) bool { return strings.EqualFold(name, host) }) {
		return "", "", false
	}
	name := api.ServiceDNSName(host)
	if !api.ValidServiceName(name) {
		return "", "", false
	}
	switch scheme := strings.ToLower(parsed.Scheme); {
	case scheme == "http" || scheme == "ws":
		parsed.Host = fmt.Sprintf("%s.svc.gregale:%d", name, api.ServiceBindingPort)
	case (scheme == "https" || scheme == "wss") && !privateHTTPS:
		parsed.Scheme = strings.TrimSuffix(scheme, "s")
		parsed.Host = fmt.Sprintf("%s.svc.gregale:%d", name, api.ServiceBindingPort)
	case scheme == "https" || scheme == "wss":
		parsed.Host = name + ".internal"
	default:
		return "", "", false
	}
	return parsed.String(), host, true
}

// SplitEnvImport divides a workload's unset keys into those the import will
// write and those that stay unset, with the reason a Compose value for them
// is not imported.
func SplitEnvImport(unset []string, plan EnvImport) (stillUnset, imported []string, reasons map[string]string) {
	for _, key := range unset {
		if _, ok := plan.Values[key]; ok {
			imported = append(imported, key)
			continue
		}
		reason, skipped := plan.Skipped[key]
		if api.AppSettablePlatformEnvKey(key) && !skipped {
			// Gregale sets it; only a Compose value it did not import is news.
			continue
		}
		stillUnset = append(stillUnset, key)
		if skipped {
			if reasons == nil {
				reasons = map[string]string{}
			}
			reasons[key] = reason
		}
	}
	return stillUnset, imported, reasons
}

func envSkipReason(key string, value *string, services []string, limits api.Limits, interpolated bool) string {
	switch {
	case api.ValidateEnvKey(key) != nil:
		return EnvSkipInvalid
	case value == nil:
		return EnvSkipHostValue
	case *value == "":
		return EnvSkipEmpty
	case len(*value) > limits.EnvValueMaxBytes:
		return EnvSkipInvalid
	case secretKey(key) || secretValue(key, *value):
		return EnvSkipSecret
	case interpolated:
		return EnvSkipInterpolated
	}
	host := valueHost(*value)
	switch {
	case slices.Contains(localHosts, host):
		return EnvSkipLocalAddress
	case clusterLocalHost(host), slices.Contains(services, host) && (host != strings.ToLower(strings.TrimSpace(*value)) || namesHost(key, host)):
		return EnvSkipServiceAddress
	}
	return ""
}

// hostKeyParts are `_`-separated key parts whose value is an address.
var hostKeyParts = []string{
	"HOST", "HOSTS", "HOSTNAME", "ADDR", "ADDRESS", "SERVER", "SERVERS", "URL", "URI", "ENDPOINT", "BROKER", "BROKERS",
	"NODE", "NODES", "PEER", "PEERS", "UPSTREAM", "TARGET", "SERVICE", "BACKEND", "PROXY", "MASTER", "PRIMARY", "REPLICA",
}

// hostKeySuffixes end a key part that runs the service and the word together:
// PGHOST, MYSQLHOST, DATABASEURL.
var hostKeySuffixes = []string{"HOST", "HOSTNAME", "ADDR", "URL"}

// namesHost reports whether a bare word that is also a service's name is that
// service's address under key. CACHE_DRIVER=redis beside a redis service is a
// choice, not an address, and the app needs it (prod hunt r149).
func namesHost(key, service string) bool {
	key = strings.ToUpper(key)
	return strings.EqualFold(key, strings.ReplaceAll(service, "-", "_")) ||
		slices.ContainsFunc(strings.Split(key, "_"), func(part string) bool {
			return slices.Contains(hostKeyParts, part) ||
				slices.ContainsFunc(hostKeySuffixes, func(suffix string) bool { return strings.HasSuffix(part, suffix) })
		})
}

// composeLiteral is a Compose value with its `$$` escapes read as `$`. ok is
// false for a value that takes one from a variable.
func composeLiteral(value string) (literal string, ok bool) {
	rest := strings.ReplaceAll(value, "$$", "")
	if strings.Contains(rest, "$") {
		return "", false
	}
	return strings.ReplaceAll(value, "$$", "$"), true
}

// clusterLocalHost is a Kubernetes cluster DNS name, which does not resolve
// on Gregale: `billing.<ns>.svc` or `billing.<ns>.svc.cluster.local`.
func clusterLocalHost(host string) bool {
	host = strings.TrimSuffix(host, ".")
	return strings.HasSuffix(host, ".svc") || strings.HasSuffix(host, ".svc.cluster.local")
}

func secretKey(key string) bool {
	for _, part := range strings.Split(key, "_") {
		if slices.Contains(secretKeyParts, part) {
			return true
		}
	}
	return false
}

func secretValue(key, value string) bool {
	if parsed, err := url.Parse(value); err == nil && parsed.User != nil {
		if _, hasPassword := parsed.User.Password(); hasPassword {
			return true
		}
	}
	return len(secretscan.ScanEnvPairs([]secretscan.Pair{{Key: key, Value: value}}, "compose")) > 0
}

// valueHost is the lower-case host a value names: a URL's host, a host:port,
// or a bare single-label name such as `db`.
// rewriteBareServiceAddress turns a host:port value that calls a project
// service the HTTP mesh serves, the form gRPC clients take
// (`productcatalogservice:3550`), into that service's mesh address,
// `productcatalogservice.svc.gregale:10081`. The mesh listener speaks HTTP/1.1
// and h2c, so a plaintext gRPC channel reaches the service's serving port.
// A host:port naming a raw TCP service or a datastore stays as it is: the
// HTTP mesh cannot carry its protocol.
func rewriteBareServiceAddress(value string, callable []string, mesh map[string]bool) (rewritten, host string, ok bool) {
	host, ok = reposcan.BareServiceAddressHost(value)
	if !ok || !mesh[host] || !slices.ContainsFunc(callable, func(name string) bool { return strings.EqualFold(name, host) }) {
		return "", "", false
	}
	name := api.ServiceDNSName(host)
	if !api.ValidServiceName(name) {
		return "", "", false
	}
	return fmt.Sprintf("%s.svc.gregale:%d", name, api.ServiceBindingPort), host, true
}

func valueHost(value string) string {
	value = strings.TrimSpace(value)
	if strings.Contains(value, "://") {
		if parsed, err := url.Parse(value); err == nil {
			return strings.ToLower(parsed.Hostname())
		}
		return ""
	}
	if host, _, err := net.SplitHostPort(value); err == nil {
		return strings.ToLower(host)
	}
	if !strings.ContainsAny(value, " /:") {
		return strings.ToLower(value)
	}
	return ""
}
