package api

import (
	"encoding/base64"
	"encoding/json"
	"slices"
	"sort"
	"strings"
)

// BuildRegistryAuthKey is the secrets.env entry that carries a builder VM's
// Docker config (ADR-20261026091500). vmmd writes it after the build's own
// secrets, so it replaces any app secret of the same name; guest-init moves
// it into a DOCKER_CONFIG directory for buildctl and never mounts it as a
// build secret.
const BuildRegistryAuthKey = "GREGALE_BUILD_REGISTRY_AUTH"

// dockerHubAuthKey is where Docker clients and BuildKit look up Docker Hub
// credentials in a Docker config.
const dockerHubAuthKey = "https://index.docker.io/v1/"

// RegistryLogin is one registry's username and password.
type RegistryLogin struct {
	Registry string
	Username string
	Password string
}

// DockerConfigJSON renders logins as a Docker config.json. Docker Hub, stored
// as registry-1.docker.io or docker.io, is keyed by its legacy index URL.
func DockerConfigJSON(logins []RegistryLogin) ([]byte, error) {
	type auth struct {
		Auth string `json:"auth"`
	}
	auths := make(map[string]auth, len(logins))
	sorted := append([]RegistryLogin(nil), logins...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Registry < sorted[j].Registry })
	for _, login := range sorted {
		key := DockerConfigAuthKey(login.Registry)
		auths[key] = auth{Auth: base64.StdEncoding.EncodeToString([]byte(login.Username + ":" + login.Password))}
	}
	return json.Marshal(struct {
		Auths map[string]auth `json:"auths"`
	}{auths})
}

// dockerHubRegistryHosts are Docker Hub's names. A project credential may be
// stored under any of them (registry-1.docker.io first, as an image
// reference resolves).
var dockerHubRegistryHosts = []string{"registry-1.docker.io", "docker.io", "index.docker.io"}

// DockerHubRegistry says host names Docker Hub.
func DockerHubRegistry(host string) bool { return slices.Contains(dockerHubRegistryHosts, host) }

// RegistryCredentialLookupHosts are the stored registry names to try for
// host, in order: Docker Hub's three for any of them, else host alone.
func RegistryCredentialLookupHosts(host string) []string {
	if DockerHubRegistry(host) {
		return slices.Clone(dockerHubRegistryHosts)
	}
	return []string{host}
}

// RegistryBrokeredHosts are the hosts a Docker client sends a registry's
// credential to: for Docker Hub its token service and both API hosts, else
// the registry itself, whose token endpoint is on the same host.
func RegistryBrokeredHosts(host string) []string {
	if DockerHubRegistry(host) {
		return []string{"auth.docker.io", "index.docker.io", "registry-1.docker.io"}
	}
	return []string{host}
}

// ValidBrokeredRegistryUsername reports whether a stored registry username
// can go into a session's Docker config beside a placeholder: Docker splits
// the login at its first colon.
func ValidBrokeredRegistryUsername(u string) bool {
	return u != "" && len(u) <= MaxRegistryUsernameLen && !strings.ContainsAny(u, ":\x00\r\n")
}

// DockerConfigAuthKey is the auths key a Docker client looks a registry's
// credential up by.
func DockerConfigAuthKey(host string) string {
	if DockerHubRegistry(host) {
		return dockerHubAuthKey
	}
	return host
}
