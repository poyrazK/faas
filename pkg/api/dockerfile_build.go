package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/lazyregexp"
)

// DockerfileBuildOptions are a source-built Compose service's build arguments
// and target stage (ADR-20261019142544), build secrets (ADR-20261022185329)
// SSH keys (ADR-20261207173000), inline Dockerfile (ADR-20261207190000) and
// build-time options (ADR-20261208130000). They apply only to Dockerfile
// builds.
type DockerfileBuildOptions struct {
	Args    map[string]string       `json:"args,omitempty"`
	Target  string                  `json:"target,omitempty"`
	Secrets []DockerfileBuildSecret `json:"secrets,omitempty"`
	SSH     []DockerfileBuildSSH    `json:"ssh,omitempty"`
	// Inline is build.dockerfile_inline: the Dockerfile itself, used in
	// place of a file in the source. The build context is unchanged.
	Inline string `json:"inline,omitempty"`
	// The rest are build-time options (ADR-20261208130000). CacheFrom are
	// registry image references BuildKit imports cache from.
	CacheFrom []string `json:"cache_from,omitempty"`
	// Network is "" (the build network) or DockerfileBuildNetworkNone.
	Network string `json:"network,omitempty"`
	// ExtraHosts are added to the RUN steps' /etc/hosts.
	ExtraHosts []HostEntry `json:"extra_hosts,omitempty"`
	// ShmSizeMB sizes the RUN steps' /dev/shm; 0 keeps BuildKit's default.
	ShmSizeMB int `json:"shm_size_mb,omitempty"`
	// Ulimits are the RUN steps' resource limits, sorted by name.
	Ulimits []DockerfileBuildUlimit `json:"ulimits,omitempty"`
	// Labels are set on the built image.
	Labels map[string]string `json:"labels,omitempty"`
	// Contexts are build.additional_contexts (ADR-20261209090000): named
	// contexts the Dockerfile reads with FROM or COPY --from, sorted by name.
	Contexts []DockerfileBuildContext `json:"contexts,omitempty"`
	// ExportImage keeps the built OCI image archive in object storage for
	// the services that read it as a service:<name> context
	// (ADR-20261209221722). Builderd acts on it; the guest never sees it.
	ExportImage bool `json:"export_image,omitempty"`
	// BuildOnly ends the deployment once its image is built and kept: a base
	// image other services read and nothing runs (ADR-20261209221722
	// amendment 2). It implies ExportImage; the guest never sees it.
	BuildOnly bool `json:"build_only,omitempty"`
}

// DockerfileBuildNetworkNone cuts a build's RUN steps off the network.
const DockerfileBuildNetworkNone = "none"

// DockerfileBuildUlimit is one build.ulimits entry; the runtime key shares
// the type (ADR-20261208170000).
type DockerfileBuildUlimit = Ulimit

// DockerfileBuildSSH forwards the private key in app secret Secret to the
// build as the BuildKit SSH id ID (RUN --mount=type=ssh,id=ID). It names the
// secret; the key is never stored here.
type DockerfileBuildSSH struct {
	ID     string `json:"id"`
	Secret string `json:"secret"`
}

// DockerfileBuildSSHDefaultID is the SSH id a bare RUN --mount=type=ssh uses.
const DockerfileBuildSSHDefaultID = "default"

// DockerfileBuildSSHSecret is the app secret that holds the key for SSH id:
// BUILD_SSH_KEY for "default", else BUILD_SSH_KEY_<ID> with the id upper-cased
// and every character other than a letter or digit made '_'.
func DockerfileBuildSSHSecret(id string) string {
	if id == DockerfileBuildSSHDefaultID {
		return "BUILD_SSH_KEY"
	}
	var b strings.Builder
	b.WriteString("BUILD_SSH_KEY_")
	for _, r := range strings.ToUpper(id) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

// DockerfileBuildSecret mounts the app secret Secret as the BuildKit secret
// ID (RUN --mount=type=secret,id=ID). It names the secret; its value is never
// stored here.
type DockerfileBuildSecret struct {
	ID     string `json:"id"`
	Secret string `json:"secret"`
}

var (
	dockerfileBuildArgName = lazyregexp.New(`^[A-Za-z_][A-Za-z0-9_]*$`)
	// BuildKit lowercases stage names; the grammar matches its stage parser.
	dockerfileBuildStageName = lazyregexp.New(`^[A-Za-z][A-Za-z0-9_.-]*$`)
	// BuildKit secret ids travel in a comma-separated --secret flag.
	dockerfileBuildSecretID = lazyregexp.New(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
)

func (o *DockerfileBuildOptions) Clone() *DockerfileBuildOptions {
	if o == nil {
		return nil
	}
	return &DockerfileBuildOptions{Args: maps.Clone(o.Args), Target: o.Target, Secrets: slices.Clone(o.Secrets), SSH: slices.Clone(o.SSH), Inline: o.Inline,
		CacheFrom: slices.Clone(o.CacheFrom), Network: o.Network, ExtraHosts: CloneHostEntries(o.ExtraHosts), ShmSizeMB: o.ShmSizeMB,
		Ulimits: slices.Clone(o.Ulimits), Labels: maps.Clone(o.Labels), Contexts: slices.Clone(o.Contexts), ExportImage: o.ExportImage, BuildOnly: o.BuildOnly}
}

// IsZero reports options that change nothing about the build.
func (o *DockerfileBuildOptions) IsZero() bool {
	return o == nil || (len(o.Args) == 0 && o.Target == "" && len(o.Secrets) == 0 && len(o.SSH) == 0 && o.Inline == "" &&
		len(o.CacheFrom) == 0 && o.Network == "" && len(o.ExtraHosts) == 0 && o.ShmSizeMB == 0 && len(o.Ulimits) == 0 && len(o.Labels) == 0 &&
		len(o.Contexts) == 0 && !o.ExportImage && !o.BuildOnly)
}

// ForGuest returns the options the builder guest receives: ExportImage and
// BuildOnly are builderd's to act on. Nil when nothing else is left.
func (o *DockerfileBuildOptions) ForGuest() *DockerfileBuildOptions {
	if o == nil || (!o.ExportImage && !o.BuildOnly) {
		return o
	}
	guest := o.Clone()
	guest.ExportImage, guest.BuildOnly = false, false
	if guest.IsZero() {
		return nil
	}
	return guest
}

// ServiceContexts returns the services whose built image the build reads
// (service:<name> contexts), in context order.
func (o *DockerfileBuildOptions) ServiceContexts() []string {
	if o == nil {
		return nil
	}
	var names []string
	for _, c := range o.Contexts {
		if c.Service != "" {
			names = append(names, c.Service)
		}
	}
	return names
}

// InlineDockerfile returns the inline Dockerfile, or "" when the build reads
// one from the source.
func (o *DockerfileBuildOptions) InlineDockerfile() string {
	if o == nil {
		return ""
	}
	return o.Inline
}

// SecretNames returns the app secrets the build reads, its build secrets'
// and its SSH keys', each once and in declaration order.
func (o *DockerfileBuildOptions) SecretNames() []string {
	if o == nil {
		return nil
	}
	var names []string
	add := func(name string) {
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	for _, secret := range o.Secrets {
		add(secret.Secret)
	}
	for _, key := range o.SSH {
		add(key.Secret)
	}
	return names
}

// TargetStage returns the target stage, or "" for the final stage.
func (o *DockerfileBuildOptions) TargetStage() string {
	if o == nil {
		return ""
	}
	return o.Target
}

// ArgNames returns the argument names, sorted.
func (o *DockerfileBuildOptions) ArgNames() []string {
	if o == nil {
		return nil
	}
	return slices.Sorted(maps.Keys(o.Args))
}

// Validate checks names, sizes and the target grammar against
// pkg/api/limits.go.
func (o *DockerfileBuildOptions) Validate() error {
	if o == nil {
		return nil
	}
	if len(o.Inline) > DockerfileInlineMaxBytes {
		return fmt.Errorf("build.dockerfile_inline is %d bytes; the limit is %d", len(o.Inline), DockerfileInlineMaxBytes)
	}
	if strings.ContainsRune(o.Inline, '\x00') {
		return fmt.Errorf("build.dockerfile_inline must not contain NUL")
	}
	if o.Inline != "" && strings.TrimSpace(o.Inline) == "" {
		return fmt.Errorf("build.dockerfile_inline is empty")
	}
	if len(o.Args) > DockerfileBuildArgsMax {
		return fmt.Errorf("build.args has %d arguments; the limit is %d", len(o.Args), DockerfileBuildArgsMax)
	}
	for _, name := range o.ArgNames() {
		value := o.Args[name]
		if !dockerfileBuildArgName.MatchString(name) {
			return fmt.Errorf("build.args name %q must be letters, digits and underscores, not starting with a digit", name)
		}
		if IsDockerfileRunnerBaseArg(name) {
			return fmt.Errorf("build.args name %q is reserved: Gregale sets %s* arguments to its runner bases", name, DockerfileRunnerBaseArgPrefix)
		}
		if len(value) > DockerfileBuildArgValueMaxBytes {
			return fmt.Errorf("build.args.%s is %d bytes; the limit is %d", name, len(value), DockerfileBuildArgValueMaxBytes)
		}
		if strings.ContainsRune(value, '\x00') {
			return fmt.Errorf("build.args.%s must not contain NUL", name)
		}
	}
	if encoded, _ := json.Marshal(o.Args); len(encoded) > DockerfileBuildArgsEncodedMaxBytes {
		return fmt.Errorf("build.args encode to %d bytes; the limit is %d", len(encoded), DockerfileBuildArgsEncodedMaxBytes)
	}
	if o.Target != "" && (len(o.Target) > DockerfileBuildTargetMaxBytes || !dockerfileBuildStageName.MatchString(o.Target)) {
		return fmt.Errorf("build.target %q is not a valid stage name", o.Target)
	}
	if len(o.Secrets) > DockerfileBuildSecretsMax {
		return fmt.Errorf("build.secrets has %d secrets; the limit is %d", len(o.Secrets), DockerfileBuildSecretsMax)
	}
	ids := make(map[string]struct{}, len(o.Secrets))
	for _, secret := range o.Secrets {
		if !dockerfileBuildSecretID.MatchString(secret.ID) {
			return fmt.Errorf("build secret id %q must be letters, digits, '.', '_' or '-', at most 128", secret.ID)
		}
		if _, duplicate := ids[secret.ID]; duplicate {
			return fmt.Errorf("build secret id %q is declared twice", secret.ID)
		}
		ids[secret.ID] = struct{}{}
		if problem := ValidateSecretKey(secret.Secret); problem != nil {
			return fmt.Errorf("build secret %q names app secret %q: %s", secret.ID, secret.Secret, problem.Detail)
		}
	}
	if len(o.SSH) > DockerfileBuildSSHMax {
		return fmt.Errorf("build.ssh has %d keys; the limit is %d", len(o.SSH), DockerfileBuildSSHMax)
	}
	sshIDs := make(map[string]struct{}, len(o.SSH))
	for _, key := range o.SSH {
		if !dockerfileBuildSecretID.MatchString(key.ID) {
			return fmt.Errorf("build.ssh id %q must be letters, digits, '.', '_' or '-', at most 128", key.ID)
		}
		if _, duplicate := sshIDs[key.ID]; duplicate {
			return fmt.Errorf("build.ssh id %q is declared twice", key.ID)
		}
		sshIDs[key.ID] = struct{}{}
		if problem := ValidateSecretKey(key.Secret); problem != nil {
			return fmt.Errorf("build.ssh id %q names app secret %q: %s", key.ID, key.Secret, problem.Detail)
		}
	}
	if err := validateDockerfileBuildContexts(o.Contexts); err != nil {
		return err
	}
	return o.validateBuildTimeOptions()
}

// SHA256 binds the builder guest's acknowledgement and the artifact cache to
// the same values. Empty options hash to "", so legacy builds are unchanged.
func (o *DockerfileBuildOptions) SHA256() string {
	if o.IsZero() {
		return ""
	}
	raw, _ := json.Marshal(o)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
