package journeys

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// namedVolumeFiles: a named volume's files are reached without a session, and
// it goes back to an earlier version (ADR-20261228053000):
//   - what a writer stored is listed and downloaded;
//   - an uploaded file is there for the next session, which owns it;
//   - an upload is refused while a session writes the volume;
//   - a comparison names what the session changed, and files are moved,
//     deleted and directories made without one;
//   - after a rollback a session reads the earlier content, and rolling back
//     again undoes it.
//
// Skips where named volumes, or their files, are off.
func (j *sandboxJourney) namedVolumeFiles(t *testing.T) {
	j.skipStorageHidden(t, sandboxNamedVolumesCapability)
	vol := j.createVolume(t, j.label+"-files", nil)
	volume := func(args ...string) cliResult {
		return j.tg.run(t, 6*time.Minute, append([]string{"sandbox", "volume"}, args...)...)
	}
	must := func(args ...string) string {
		t.Helper()
		res := volume(args...)
		if res.exit != 0 {
			t.Fatalf("sandbox volume %s: exit %d: %s", strings.Join(args, " "), res.exit, j.tg.redact(tail(string(res.stderr), 500)))
		}
		return string(res.stdout)
	}
	if res := volume("file", "list", vol.Name, "--json"); res.problemCode() == "sandbox_unsupported" {
		t.Skipf("volume files are switched off on this installation: %s", res.problem())
	}

	dir := t.TempDir()
	local := filepath.Join(dir, "config.txt")
	if err := os.WriteFile(local, []byte("uploaded\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Into an empty volume, before any session wrote it.
	start := time.Now()
	must("file", "upload", vol.Name, local, "/conf/config.txt")
	t.Logf("uploaded in %s", time.Since(start).Round(time.Millisecond))
	before := j.waitVolume(t, vol.ID, func(v volumeView) bool { return v.LatestVersion != nil })
	writer := j.createVolumeSession(t, vol.Name, "/data", "rw")
	wtok := j.waitReady(t, writer)
	if got := j.mustRunIn(t, writer, wtok, "cat /data/conf/config.txt"); got != "uploaded" {
		t.Errorf("the session reads %q from the uploaded file", got)
	}
	j.mustRunIn(t, writer, wtok, "echo changed > /data/conf/config.txt && echo made > /data/conf/new.txt")
	if res := volume("file", "upload", vol.Name, local, "/conf/config.txt", "--json"); res.exit == 0 || res.problemCode() != "sandbox_volume_in_use" {
		t.Errorf("an upload under a writer: exit %d %s", res.exit, res.problem())
	}
	j.tg.apiCall("DELETE", "/v1/sandboxes/"+writer, nil, j.key)
	written := j.waitVolume(t, vol.ID, func(v volumeView) bool { return v.WriterSandboxID == "" && v.LatestVersion != nil })
	if written.LatestVersion.ID == before.LatestVersion.ID {
		t.Fatalf("the writer closed without a version of its own")
	}

	if out := must("file", "list", vol.Name, "/conf"); !strings.Contains(out, "config.txt") || !strings.Contains(out, "new.txt") {
		t.Errorf("the listing is %q", out)
	}
	read := func(path string, extra ...string) string {
		t.Helper()
		return strings.TrimSpace(must(append([]string{"file", "download", vol.Name, path, "-"}, extra...)...))
	}
	if got := read("/conf/config.txt"); got != "changed" {
		t.Errorf("the download is %q, want what the session wrote", got)
	}
	if got := read("/conf/config.txt", "--version", before.LatestVersion.ID); got != "uploaded" {
		t.Errorf("the earlier version's download is %q", got)
	}

	if out := must("diff", vol.Name, before.LatestVersion.ID, written.LatestVersion.ID); !strings.Contains(out, "/conf/config.txt") || !strings.Contains(out, "/conf/new.txt") {
		t.Errorf("the comparison is %q", out)
	}
	must("directory", "create", vol.Name, "/out/today")
	must("file", "move", vol.Name, "/conf/new.txt", "/out/today/moved.txt")
	must("file", "delete", vol.Name, "/conf", "--recursive")
	if got := read("/out/today/moved.txt"); got != "made" {
		t.Errorf("the moved file is %q", got)
	}
	if out := must("file", "list", vol.Name, "/"); strings.Contains(out, "conf") || !strings.Contains(out, "out") {
		t.Errorf("after the delete the listing is %q", out)
	}

	start = time.Now()
	must("rollback", vol.Name, "--to", before.LatestVersion.ID)
	t.Logf("rolled back in %s", time.Since(start).Round(time.Millisecond))
	reader := j.createVolumeSession(t, vol.Name, "/data", "rw")
	rtok := j.waitReady(t, reader)
	if got := j.mustRunIn(t, reader, rtok, "cat /data/conf/config.txt; ls /data/conf"); got != "uploaded\nconfig.txt" {
		t.Errorf("after the rollback a session reads %q", got)
	}
	j.tg.apiCall("DELETE", "/v1/sandboxes/"+reader, nil, j.key)
	j.waitVolume(t, vol.ID, func(v volumeView) bool { return v.WriterSandboxID == "" })
	must("rollback", vol.Name, "--to", written.LatestVersion.ID)
	if got := read("/conf/new.txt"); got != "made" {
		t.Errorf("after undoing the rollback new.txt is %q", got)
	}
}
