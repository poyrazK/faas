// coverage_test.go — fill the remaining pkg/daemonunitspec coverage
// gaps that registry_test.go deliberately doesn't touch. Targets
// the per-daemon UnitXxx() constructors and the load-bearing shape
// invariants on every one:
//
//   - Each daemon's unit shape (Description, ExecStart, Type,
//     Restart, WantedBy) is non-empty and well-formed.
//   - ExecStart points at /opt/faas/current/bin/.
//   - PrivateTmp invariant — load-bearing only for vmmd and
//     schedd (the documented cases at vmmd.go:18-22 referencing
//     run 30839233808). Other daemons have PrivateTmp=true by
//     default (their bind-mount / dial contract differs).
//   - For vmmd + schedd, ReadWritePaths must include /run/faas.
//   - Registry invariants: only imaged is best-effort, lifecycle
//     Probe is in the closed set, UnitByName surfaces every
//     descriptor plus an error for unknown names.
//
// Conventions: whitebox `package daemonunitspec` (matches the
// pre-existing *_test.go files).

package daemonunitspec

// spec: §13

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/daemonunit"
)

// assertBasicShape is the unconditional shape check every daemon
// unit must satisfy.
func assertBasicShape(t *testing.T, name string, u daemonunit.Unit) {
	t.Helper()
	if u.Description == "" {
		t.Errorf("%s: Description empty", name)
	}
	if u.ExecStart == "" {
		t.Errorf("%s: ExecStart empty", name)
	}
	if !strings.HasPrefix(u.ExecStart, "/opt/faas/current/bin/") {
		t.Errorf("%s: ExecStart = %q, want /opt/faas/current/bin/ prefix", name, u.ExecStart)
	}
	if u.WantedBy != "multi-user.target" {
		t.Errorf("%s: WantedBy = %q, want multi-user.target", name, u.WantedBy)
	}
	if u.Type != "notify" {
		t.Errorf("%s: Type = %q, want notify", name, u.Type)
	}
	if u.Restart == "" {
		t.Errorf("%s: Restart empty", name)
	}
	// PrivateTmp must be a non-nil bool pointer (we neither
	// allow nil nor unset; every daemon gets an explicit value).
	if u.PrivateTmp == nil {
		t.Errorf("%s: PrivateTmp nil (must be explicit true or false)", name)
	}
}

func hasReadWrite(u daemonunit.Unit, path string) bool {
	for _, p := range u.ReadWritePaths {
		if p == path {
			return true
		}
	}
	return false
}

func hasEnvironment(u daemonunit.Unit, key, value string) bool {
	for _, env := range u.Environment {
		if env.Key == key && env.Value == value {
			return true
		}
	}
	return false
}

func hasLoadCredential(u daemonunit.Unit, name, path string) bool {
	for _, cred := range u.LoadCredential {
		if cred.Name == name && cred.Path == path && !cred.Optional {
			return true
		}
	}
	return false
}

func TestOutbounddReceivesFleetIdentityOnlyAsCredential(t *testing.T) {
	u := UnitOutboundd()
	if !hasEnvironment(u, "FAAS_FLEET_AGE_IDENTITY_PATH", "%d/faas_fleet_age_identity") {
		t.Fatal("outboundd fleet identity path is not a systemd credential path")
	}
	if !hasLoadCredential(u, "faas_fleet_age_identity", "/etc/faas/secrets/fleet.age") {
		t.Fatal("outboundd is missing its fleet identity LoadCredential")
	}
}

func hasOptionalLoadCredential(u daemonunit.Unit, name, path string) bool {
	for _, cred := range u.LoadCredential {
		if cred.Name == name && cred.Path == path && cred.Optional {
			return true
		}
	}
	return false
}

// --- per-daemon UnitXxx() constructors ------------------------------

func TestUnitVmmd_Shape(t *testing.T) {
	u := UnitVmmd()
	assertBasicShape(t, "vmmd", u)
	// vmmd is the only documented PrivateTmp=false case
	// (wipe-comment at vmmd.go:18-22 referencing run 30839233808).
	if u.PrivateTmp == nil || *u.PrivateTmp {
		t.Errorf("vmmd: PrivateTmp = %v, want BoolPtr(false) (load-bearing bug per wipe-comment run 30839233808)", u.PrivateTmp)
	}
	if !hasReadWrite(u, "/run/faas") {
		t.Errorf("vmmd: missing ReadWritePaths=/run/faas")
	}
	if !hasReadWrite(u, "/srv/fc") {
		t.Errorf("vmmd: missing ReadWritePaths=/srv/fc (jailer tmpfs)")
	}
	if !hasReadWrite(u, "/sys/fs/cgroup/faas.slice") {
		t.Errorf("vmmd: missing ReadWritePaths=/sys/fs/cgroup/faas.slice (snapshot memory headroom)")
	}
	// vmmd is the only root component — no User/Group by design.
	if u.User != "" {
		t.Errorf("vmmd: User = %q, want empty (root by design)", u.User)
	}
	if u.Slice != FaasCPSlice {
		t.Errorf("vmmd: Slice = %q, want %q", u.Slice, FaasCPSlice)
	}
	if len(u.AmbientCapabilities) == 0 {
		t.Error("vmmd: AmbientCapabilities empty (CAP_NET_BIND_SERVICE expected)")
	}
	if len(u.CapabilityBoundingSet) == 0 {
		t.Error("vmmd: CapabilityBoundingSet empty (root service must not inherit the full host capability set)")
	}
	if u.RestrictNamespaces {
		t.Error("vmmd: RestrictNamespaces enabled (vmmd must create tenant namespaces)")
	}
	if u.ProtectProc != "" {
		t.Errorf("vmmd: ProtectProc = %q, want empty (vmmd inspects cross-UID jailer children)", u.ProtectProc)
	}
	// Without the errno a refused call kills vmmd, or the VM that made it.
	if len(u.SystemCallFilter) != 1 || !strings.HasPrefix(u.SystemCallFilter[0], "~") || u.SystemCallErrorNumber != "EPERM" {
		t.Errorf("vmmd: SystemCallFilter = %q with errno %q, want one deny list answered with EPERM", u.SystemCallFilter, u.SystemCallErrorNumber)
	}
	for _, path := range []string{"-/proc/sys/kernel", "-/sys/kernel/uevent_helper"} {
		if !slices.Contains(u.ReadOnlyPaths, path) {
			t.Errorf("vmmd: ReadOnlyPaths %v lack %s (a write there runs a program as root outside the unit)", u.ReadOnlyPaths, path)
		}
	}
	if !slices.Contains(u.InaccessiblePaths, "-/proc/sys/fs/binfmt_misc") {
		t.Errorf("vmmd: InaccessiblePaths = %v; read-only does not hold for an automount that comes up later", u.InaccessiblePaths)
	}
	// ExecStartPre must include the /run/faas chown/chmod
	// re-assertion (load-bearing — wipes any hand-edit drift).
	found := false
	for _, c := range u.ExecStartPre {
		if strings.Contains(c, "/run/faas") {
			found = true
		}
	}
	if !found {
		t.Errorf("vmmd: ExecStartPre missing /run/faas hook: %v", u.ExecStartPre)
	}
}

func TestUnitApid_Shape(t *testing.T) {
	u := UnitApid()
	assertBasicShape(t, "apid", u)
	foundSocket := false
	for _, requirement := range u.Requires {
		if requirement == "faas-apid.socket" {
			foundSocket = true
			break
		}
	}
	if !foundSocket {
		t.Errorf("apid: Requires = %v, want durable faas-apid.socket", u.Requires)
	}
	if u.User != "faas-apid" {
		t.Errorf("apid: User = %q, want faas-apid", u.User)
	}
	if u.Slice != FaasCPSlice {
		t.Errorf("apid: Slice = %q, want %q", u.Slice, FaasCPSlice)
	}
	if !hasEnvironment(u, "FAAS_BILLING_MODE", "live") {
		t.Error("apid: missing live billing mode default")
	}
	if !hasEnvironment(u, "FAAS_HOST_HMAC_KEY_PATH", "%d/faas_host_hmac_key") {
		t.Error("apid: missing FAAS_HOST_HMAC_KEY_PATH credential-dir environment")
	}
	if !hasLoadCredential(u, "faas_host_hmac_key", "/etc/faas/secrets/host.hmac.key") {
		t.Error("apid: missing required faas_host_hmac_key LoadCredential")
	}
	if !hasEnvironment(u, "FAAS_FLEET_AGE_RECIPIENT_PATH", "%d/faas_fleet_age_recipient") {
		t.Error("apid: fleet age recipient bypasses the systemd credential directory")
	}
	if !hasLoadCredential(u, "faas_fleet_age_recipient", "/etc/faas/secrets/fleet.age.pub") {
		t.Error("apid: missing required faas_fleet_age_recipient LoadCredential")
	}
	if !hasEnvironment(u, "FAAS_HOST_AGE_RECIPIENT_PATH", "%d/faas_host_age_recipient") {
		t.Error("apid: host age recipient bypasses the systemd credential directory")
	}
	if !hasLoadCredential(u, "faas_host_age_recipient", "/etc/faas/secrets/host.age.pub") {
		t.Error("apid: missing required faas_host_age_recipient LoadCredential")
	}
	if !hasEnvironment(u, "FAAS_LOG_ARCHIVE_CREDS_PATH", "%d/faas_archive_creds") {
		t.Error("apid: missing optional log archive credential-dir environment")
	}
	if !hasOptionalLoadCredential(u, "faas_archive_creds", "/etc/faas/secrets/storage-box/archive-creds.json") {
		t.Error("apid: missing optional faas_archive_creds LoadCredential")
	}
	if !hasReadWrite(u, "/srv/fc") {
		t.Error("apid: missing artifact lifecycle access to /srv/fc")
	}
}

func TestUnitSchedd_Shape(t *testing.T) {
	u := UnitSchedd()
	assertBasicShape(t, "schedd", u)
	// schedd is the second documented PrivateTmp=false case
	// (wipe-comment at schedd.go:8-18 referencing run 30839233808).
	if u.PrivateTmp == nil || *u.PrivateTmp {
		t.Errorf("schedd: PrivateTmp = %v, want BoolPtr(false) (load-bearing bug per wipe-comment run 30839233808)", u.PrivateTmp)
	}
	if !hasReadWrite(u, "/run/faas") {
		t.Errorf("schedd: missing ReadWritePaths=/run/faas")
	}
	if u.User != "faas-schedd" {
		t.Errorf("schedd: User = %q, want faas-schedd", u.User)
	}
	if u.Slice != FaasCPSlice {
		t.Errorf("schedd: Slice = %q, want %q", u.Slice, FaasCPSlice)
	}
	if u.MemoryMax == "" {
		t.Error("schedd: MemoryMax empty")
	}
	if !hasEnvironment(u, "FAAS_HOST_AGE_IDENTITY_PATH", "%d/host.age") {
		t.Error("schedd: missing host.age credential-dir environment")
	}
	if !hasLoadCredential(u, "host.age", "/etc/faas/secrets/host.age") {
		t.Error("schedd: missing required host.age LoadCredential")
	}
	if !hasOptionalLoadCredential(u, "host.age.previous", "/etc/faas/secrets/host.age.previous") {
		t.Error("schedd: missing optional host.age.previous LoadCredential")
	}
	if !hasEnvironment(u, "FAAS_SIGN_PUB", "%d/faas_sign_pub") {
		t.Error("schedd: signing public key bypasses the systemd credential directory")
	}
	if !hasLoadCredential(u, "faas_sign_pub", "/etc/faas/secrets/sign-pub.pem") {
		t.Error("schedd: missing signing public key LoadCredential")
	}
}

func TestUnitBuilderd_Shape(t *testing.T) {
	// builderd is best-effort with respect to apid ordering;
	// the comment at registry.go:67-82 explains why.
	u := UnitBuilderd()
	assertBasicShape(t, "builderd", u)
	if u.User != "faas-builderd" {
		t.Errorf("builderd: User = %q", u.User)
	}
	if u.Slice != FaasCPSlice {
		t.Errorf("builderd: Slice = %q, want %q", u.Slice, FaasCPSlice)
	}
	// Pin After does NOT contain apid (cross-host split-box
	// ordering — comment at registry.go:73-81).
	for _, a := range u.After {
		if a == "apid" {
			t.Errorf("builderd: After must NOT include apid (cross-host split-box): got %v", u.After)
		}
	}
	if !hasReadWrite(u, "/var/cache/faas/builds") {
		t.Error("builderd: missing ReadWritePaths=/var/cache/faas/builds")
	}
}

func TestUnitGatewaydInternal_Shape(t *testing.T) {
	u := UnitGatewaydInternal()
	if !hasEnvironment(u, "FAAS_HOST_KEY_PATH", "%d/host.age") {
		t.Fatal("gatewayd-internal must receive the host identity used to unseal public Basic auth")
	}
	if !hasLoadCredential(u, "host.age", "/etc/faas/secrets/host.age") {
		t.Error("gatewayd-internal: missing required host.age LoadCredential")
	}
	if !hasOptionalLoadCredential(u, "host.age.previous", "/etc/faas/secrets/host.age.previous") {
		t.Error("gatewayd-internal: missing optional host.age.previous LoadCredential")
	}
	assertBasicShape(t, "gatewayd-internal", u)
	if u.Slice != FaasCPSlice {
		t.Errorf("gatewayd-internal: Slice = %q, want %q", u.Slice, FaasCPSlice)
	}
	if !hasEnvironment(u, "FAAS_LOG_ARCHIVE_CREDS_PATH", "%d/faas_archive_creds") {
		t.Error("gatewayd-internal: missing optional log archive credential-dir environment")
	}
	if !hasOptionalLoadCredential(u, "faas_archive_creds", "/etc/faas/secrets/storage-box/archive-creds.json") {
		t.Error("gatewayd-internal: missing optional faas_archive_creds LoadCredential")
	}
	if !hasReadWrite(u, "/var/lib/faas/egress-meter") {
		t.Error("gatewayd-internal: missing durable egress metering access")
	}
}

func TestUnitGatewaydPublic_Shape(t *testing.T) {
	u := UnitGatewaydPublic()
	assertBasicShape(t, "gatewayd-public", u)
	if u.Slice != FaasCPSlice {
		t.Errorf("gatewayd-public: Slice = %q, want %q", u.Slice, FaasCPSlice)
	}
	if !hasEnvironment(u, "FAAS_TRUSTED_INGRESS_CIDRS", "127.0.0.0/8,::1/128") {
		t.Error("gatewayd-public: missing loopback TLS terminator trust boundary")
	}
}

func TestUnitGithubd_Shape(t *testing.T) {
	u := UnitGithubd()
	assertBasicShape(t, "githubd", u)
	// githubd's User is "faas" (not "faas-githubd") per
	// githubd.go:39 — the daemon runs under the shared
	// group-managed user identity.
	if u.User != "faas" {
		t.Errorf("githubd: User = %q, want faas", u.User)
	}
	if u.Slice != FaasCPSlice {
		t.Errorf("githubd: Slice = %q, want %q", u.Slice, FaasCPSlice)
	}
	if !hasReadWrite(u, "/var/lib/faas") {
		t.Errorf("githubd: missing ReadWritePaths=/var/lib/faas (attribution hmac + bot creds)")
	}
	// githubd owns /run/faas/githubd.sock — pin it lists /run/faas
	// in ReadWritePaths (the bug class is PrivateTmp=true on the
	// home unit, which only breaks siblings; sibling-safe here).
	if !hasReadWrite(u, "/run/faas") {
		t.Errorf("githubd: missing ReadWritePaths=/run/faas (githubd.sock home)")
	}
	if !hasEnvironment(u, "FAAS_HOST_AGE_PUB", "%d/faas_fleet_age_recipient") {
		t.Error("githubd: fleet age recipient bypasses the systemd credential directory")
	}
	if !hasLoadCredential(u, "faas_fleet_age_recipient", "/etc/faas/secrets/fleet.age.pub") {
		t.Error("githubd: missing fleet age recipient LoadCredential")
	}
	if !hasEnvironment(u, "FAAS_GITHUB_APP_KEY_PATH", "%d/faas_github_app_key_unit") {
		t.Error("githubd: App private key bypasses the systemd credential directory")
	}
	if !hasLoadCredential(u, "faas_github_app_key_unit", "/etc/faas/secrets/githubd/app.pem") {
		t.Error("githubd: missing App private key LoadCredential")
	}
}

func TestUnitImaged_Shape(t *testing.T) {
	// imaged is the only best-effort (Critical:false) daemon.
	// Pin its unit shape anyway — Regression finding E1.
	u := UnitImaged()
	assertBasicShape(t, "imaged", u)
	if u.User != "faas-imaged" {
		t.Errorf("imaged: User = %q", u.User)
	}
	if u.Slice != FaasCPSlice {
		t.Errorf("imaged: Slice = %q, want %q", u.Slice, FaasCPSlice)
	}
	// CAP_FOWNER joined the pair when the Grype scan path was fixed. cap_sys_admin
	// must never appear here (ADR-075: vmmd is the only mount owner).
	wantCaps := []string{"CAP_CHOWN", "CAP_DAC_OVERRIDE", "CAP_FOWNER"}
	if !reflect.DeepEqual(u.AmbientCapabilities, wantCaps) {
		t.Errorf("imaged: AmbientCapabilities = %v, want %v", u.AmbientCapabilities, wantCaps)
	}
	for _, c := range u.AmbientCapabilities {
		if strings.EqualFold(c, "CAP_SYS_ADMIN") {
			t.Errorf("imaged: AmbientCapabilities must never contain %q (ADR-075)", c)
		}
	}
	// imaged does NOT dial /run/faas sockets — it talks to vmmd
	// over faas-cp.slice dependency instead. Pin the FAAS_BASE_*
	// staging-root env wiring (load-bearing per imaged.go:22-25).
	for _, kv := range u.Environment {
		if kv.Key == "FAAS_BASE_STAGING_ROOT" && kv.Value != "/dev/shm/faas-base-staging" {
			t.Errorf("imaged: FAAS_BASE_STAGING_ROOT = %q, want /dev/shm/faas-base-staging (tmpfs — ext4 /tmp breaks overlay mount)", kv.Value)
		}
	}
}

func TestUnitMeterd_Shape(t *testing.T) {
	u := UnitMeterd()
	assertBasicShape(t, "meterd", u)
	if u.User != "faas-meterd" {
		t.Errorf("meterd: User = %q", u.User)
	}
	if u.Slice != FaasCPSlice {
		t.Errorf("meterd: Slice = %q, want %q", u.Slice, FaasCPSlice)
	}
	if !hasEnvironment(u, "FAAS_BILLING_MODE", "live") {
		t.Error("meterd: missing live billing mode default")
	}
	if !hasReadWrite(u, "/var/log/faas") {
		t.Errorf("meterd: missing ReadWritePaths=/var/log/faas")
	}
	if !hasEnvironment(u, "FAAS_PROMETHEUS_URL", "http://127.0.0.1:9095") {
		t.Error("meterd: missing local Prometheus endpoint for alert evaluation")
	}
	if !hasEnvironment(u, "FAAS_HOST_AGE_IDENTITY_PATH", "%d/faas_fleet_age_identity") {
		t.Error("meterd: missing fleet age credential path for webhook secret decryption")
	}
	if !hasLoadCredential(u, "faas_host_age_identity", "/etc/faas/secrets/host.age") {
		t.Error("meterd: missing current host age identity LoadCredential")
	}
	if !hasOptionalLoadCredential(u, "faas_host_age_identity_previous", "/etc/faas/secrets/host.age.previous") {
		t.Error("meterd: missing optional previous host age identity LoadCredential")
	}
}

func TestUnitS3Gateway_OptionalShape(t *testing.T) {
	u := UnitS3Gateway()
	assertBasicShape(t, "s3-gatewayd", u)
	if u.User != "faas" {
		t.Errorf("s3-gatewayd: User = %q, want faas", u.User)
	}
	if u.Slice != FaasCPSlice {
		t.Errorf("s3-gatewayd: Slice = %q, want %q", u.Slice, FaasCPSlice)
	}
	if !hasReadWrite(u, "/var/spool/faas/s3-gatewayd") {
		t.Error("s3-gatewayd: missing bounded upload spool ReadWritePaths entry")
	}
	if !hasEnvironment(u, "FAAS_OBJECT_STORAGE_CONFIG", "/etc/faas/object-storage.json") {
		t.Error("s3-gatewayd: provider registry path is not pinned in the unit")
	}
	if !hasLoadCredential(u, "faas_host_age_identity", "/etc/faas/secrets/host.age") {
		t.Error("s3-gatewayd: current host age identity is not a systemd credential")
	}
	if !hasOptionalLoadCredential(u, "faas_host_age_identity_previous", "/etc/faas/secrets/host.age.previous") {
		t.Error("s3-gatewayd: previous host age identity is not an optional systemd credential")
	}
}

func TestOptionalRegistry_ExplicitlyConfiguredDataPlanes(t *testing.T) {
	want := []string{"s3-gatewayd", "bridged", "apid-clone-worker", "apid-data-pipeline-worker", "apid-data-pipeline-alert-worker", "maild", "livequeryd", "mcp-bridge", "agentd", "edgednsd", "signd", "secretd", "neond", "gatewayd-public-edge", "s3-gatewayd-compute", "pgproxyd", "dbbackupd"}
	got := make([]string, 0, len(OptionalRegistry))
	for _, entry := range OptionalRegistry {
		got = append(got, entry.Name)
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("optional registry = %v, want %v", got, want)
	}
	for _, core := range Registry {
		if slices.Contains(want, core.Name) {
			t.Fatal("optional workers and data planes must stay out of the always-on registry")
		}
	}
}

// --- Registry invariants --------------------------------------------

func TestRegistry_OptionalDaemonsAreBestEffort(t *testing.T) {
	// Pin the Critical-vs-best-effort split: only imaged is
	// best-effort (the dep that pre-dates the ADR-110 builderd
	// addition). Adding a second best-effort daemon must surface
	// here.
	var best []string
	for _, e := range Registry {
		if !e.Critical {
			best = append(best, e.Name)
		}
	}
	if len(best) != 2 || best[0] != "imaged" || best[1] != "profiled" {
		t.Errorf("best-effort daemons = %v, want [imaged profiled]", best)
	}
}

func TestRegistry_LifecycleProbesAreAllKnown(t *testing.T) {
	// Pin the closed set of Probe values (registry.go:32-36).
	known := map[Probe]bool{ProbeSystemd: true, ProbeUnix: true, ProbeTCP: true}
	for _, e := range Registry {
		if !known[e.Lifecycle.Probe] {
			t.Errorf("%s: lifecycle.Probe = %q, want one of systemd/unix/tcp", e.Name, e.Lifecycle.Probe)
		}
		// TCP and Unix probes must carry a ProbeTarget.
		if e.Lifecycle.Probe != ProbeSystemd && e.Lifecycle.Probe != "" {
			if e.Lifecycle.ProbeTarget == "" {
				t.Errorf("%s: ProbeTarget empty for probe %q", e.Name, e.Lifecycle.Probe)
			}
		}
		if e.Lifecycle.ReadyzURL == "" {
			t.Errorf("%s: ReadyzURL must be declared for deploy verification", e.Name)
		}
	}
}

func TestRegistry_UnitConstructorsNonNil(t *testing.T) {
	// registry.go:23-28 — every Entry must carry a Unit
	// constructor. A nil value here surfaces as a renderer nil
	// deref at cd-controlplane restart-loop emit time.
	for _, e := range Registry {
		if e.Unit == nil {
			t.Errorf("%s: Unit constructor nil", e.Name)
		}
	}
}

// Control-plane secrets live below a root-owned 0700 directory. systemd can
// read them before dropping privileges and expose per-service copies through
// %d, but a non-root daemon cannot traverse the source directory itself.
func TestUnprivilegedUnits_DoNotReadSecretsDirectoryDirectly(t *testing.T) {
	for _, entry := range UnitEntries() {
		u := entry.Unit()
		if u.User == "" || u.User == "root" {
			continue
		}
		for _, env := range u.Environment {
			if strings.HasPrefix(env.Value, "/etc/faas/secrets/") {
				t.Errorf("%s: %s points directly at root-only secrets path %q; use LoadCredential and %%d", entry.Name, env.Key, env.Value)
			}
		}
	}
}

// --- UnitByName + unknown error path -------------------------------

func TestUnitByName_EveryRegistryEntryResolves(t *testing.T) {
	for _, e := range Registry {
		got, err := UnitByName(e.Name)
		if err != nil {
			t.Errorf("UnitByName(%q): %v", e.Name, err)
			continue
		}
		if got.Description == "" {
			t.Errorf("UnitByName(%q): empty Description", e.Name)
		}
	}
}

func TestUnitByName_UnknownReturnsErrorListingKnown(t *testing.T) {
	// registry.go:101 — the unknown-daemon error message lists
	// the known descriptors so a renderer reaches a useful
	// debugging surface.
	_, err := UnitByName("not-a-daemon")
	if err == nil {
		t.Fatal("err = nil, want unknown-daemon error")
	}
	for _, e := range Registry {
		if !strings.Contains(err.Error(), e.Name) {
			t.Errorf("err = %v, want %q in chain", err, e.Name)
		}
	}
}

// --- FaasCPSlice constant -------------------------------------------

func TestFaasCPSliceName(t *testing.T) {
	if FaasCPSlice != "faas-cp.slice" {
		t.Errorf("FaasCPSlice = %q, want faas-cp.slice", FaasCPSlice)
	}
}
