package journeys

import (
	"net/http"
	"strings"
	"testing"
)

// bucketFolder (ADR-20261231182920): a session reads a prefix of an app's
// bucket as a folder, without a key and without a network, sees nothing above
// the prefix, cannot write, and cannot be checkpointed. Skips where bucket
// folders are off.
func (j *sandboxJourney) bucketFolder(t *testing.T) {
	b := &journeyBucket{app: j.tg.app(t, "sbx-bucket")}
	mount := func(prefix, path string) map[string]any {
		return map[string]any{"app": b.app, "bucket": objectBucket, "prefix": prefix, "mount_path": path}
	}
	probe := j.tg.apiCall(http.MethodPost, "/v1/sandboxes", map[string]any{
		"preset": "codex", "buckets": []any{mount("", "/data")}, "labels": map[string]string{"gregale.dev/e2ej-probe": "x"},
	}, j.key)
	if probe.err != nil {
		t.Fatalf("probe bucket folders: %v", probe.err)
	}
	if problemCode(probe.body) == "sandbox_buckets_disabled" {
		t.Skipf("bucket folders are off on this installation: %s", tail(string(probe.body), 300))
	}
	t.Cleanup(func() { j.tg.removeBucket(t, j.key, b) })
	j.tg.addBucket(t, b)
	large := strings.Repeat("0123456789abcdef", 3<<16) // 3 MiB: more than one read
	for key, body := range map[string]string{"shown/dir/héllo wörld.txt": "from the bucket\n", "shown/large.txt": large, "hidden.txt": "not in the prefix"} {
		if put := j.tg.signedTransfer(t, j.key, b, http.MethodPut, key, []byte(body)); put.status != http.StatusOK {
			t.Fatalf("upload %q: %s", key, j.tg.redact(put.String()))
		}
	}

	id := j.createSession(t, map[string]any{"network": map[string]string{"mode": "none"}, "buckets": []any{mount("shown/", "/data")}})
	defer j.tg.apiCall(http.MethodDelete, "/v1/sandboxes/"+id, nil, j.key)
	token := j.waitReady(t, id)
	if out := j.mustRunIn(t, id, token, `ls /data && cat "/data/dir/héllo wörld.txt"`); out != "dir\nlarge.txt\nfrom the bucket" {
		t.Errorf("the folder shows %q", tail(out, 300))
	}
	if out := j.mustRunIn(t, id, token, `wc -c < /data/large.txt; tail -c 16 /data/large.txt`); strings.Join(strings.Fields(out), " ") != "3145728 0123456789abcdef" {
		t.Errorf("the large object reads as %q", tail(out, 300))
	}
	if out := j.run(t, id, token, "", "echo x > /data/new.txt"); out.ExitCode == 0 {
		t.Error("the session wrote into the bucket's folder")
	}
	if out := j.mustRunIn(t, id, token, "env; cat /proc/mounts"); strings.Contains(out, "GRGW") || strings.Contains(out, objectBucket) {
		t.Error("the session can see a storage key or the bucket's name")
	}
	if res := j.tg.apiCall(http.MethodPost, "/v1/sandboxes/"+id+"/checkpoints", map[string]string{"name": j.tg.slug("bucket")}, j.key); res.status < 400 {
		t.Errorf("a session with a bucket was checkpointed: %d", res.status)
	}
}
