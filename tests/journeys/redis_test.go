package journeys

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Redis-compatible caches (ADR-20261116192126) are a preview on Hobby, Pro
// and Scale; ADR-20261208222405 moves them to beta once this journey passes
// on production. apid serves them only to accounts the managed-redis
// capability admits, and the journey skips while the account's capabilities
// report it hidden.

// redisJourney is the state TestManagedRedis's steps share.
type redisJourney struct {
	tg      *target
	cache   string
	app     string
	base    string
	deleted bool
}

// TestManagedRedis is a customer's managed Redis journey through the CLI and
// an app's public URL: create a cache, bind it to an app, write through the
// app, read through `redis connect --read-only` (which refuses a write with
// NOPERM), then check the data survives the cache parking and waking, a
// restart, and a resize (which copies the data to a new VM). Last, `redis
// export` and `redis import --replace` bring back exactly the exported data.
func TestManagedRedis(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	skipHidden(t, hiddenCapabilities(t, tg), "managed-redis")
	j := &redisJourney{tg: tg}
	j.app = tg.app(t, "redis-app")
	j.base = tg.appURL(j.app)
	// A cache counts in its own pool (api.RedisCachesMax), not the plan's
	// app slots (ADR-20261116192126 amendment 4, shipped before rc.400 and
	// so on every target the journeys run against), so it takes no app slot.
	j.cache = tg.slug("redis")
	t.Cleanup(func() { j.cleanupCache(t) })
	s := newStory(t)
	s.step("create_cache", j.createCache)
	s.step("bind_and_deploy", j.bindAndDeploy)
	s.step("write", j.write)
	s.check("connect_reads_and_read_only_refuses_writes", j.connect)
	s.check("data_kept_across_park_and_wake", j.parkAndWake)
	s.check("data_kept_across_restart", j.restart)
	s.check("data_kept_across_resize", j.resize)
	// Last: it rewrites the keys the checks above read.
	s.check("export_then_import_restores_data", j.exportImport)
}

func (j *redisJourney) createCache(t *testing.T) {
	res := j.tg.run(t, 5*time.Minute, "redis", "create", j.cache, "--memory", "64")
	if res.exit != 0 {
		if code := res.problemCode(); code == "managed_redis_not_in_plan" {
			t.Skipf("the journey account's plan has no managed Redis (%s)", res.problem())
		}
		t.Fatalf("redis create %s failed (exit %d): %s", j.cache, res.exit, res.problem())
	}
	doc := object(t, res.stdout)
	if str(doc, "host") == "" || num(doc, "port") != 6379 || num(doc, "memory_mb") != 64 {
		t.Fatalf("redis create returned an unexpected cache: %s", compact(doc))
	}
}

// bindAndDeploy deploys the probe app, binds the cache to it and redeploys,
// so the app starts with REDIS_URL set.
func (j *redisJourney) bindAndDeploy(t *testing.T) {
	src := redisProbeSource(t)
	j.tg.deploy(t, j.app, "--path", src)
	res := j.tg.ok(t, 2*time.Minute, "redis", "bind", j.cache, "--app", j.app)
	if doc := object(t, res.stdout); str(doc, "env_key") != "REDIS_URL" {
		t.Fatalf("redis bind returned an unexpected binding: %s", compact(doc))
	}
	j.tg.deploy(t, j.app, "--path", src, "--rollout", "immediate")
	eventually(t, "the app sees REDIS_URL", 3*time.Minute, 5*time.Second, func() (bool, string) {
		r := get(j.base + "/")
		if r.status != http.StatusOK {
			return false, r.String()
		}
		return strings.Contains(string(r.body), `"bound":true`), string(r.body)
	})
}

func (j *redisJourney) write(t *testing.T) {
	got := j.redis(t, "first write", "SET greeting hello", "SET counter 41", "INCR counter", "GET greeting")
	if got[0] != "+OK\r\n" || got[2] != ":42\r\n" || got[3] != "$5\r\nhello\r\n" {
		t.Fatalf("first write: %q", got)
	}
}

// connect reads through `gregale redis connect` (ADR-20261116192126
// amendment 6) and checks a read-only session cannot write: the cache proxy
// answers NOPERM. The command after -- runs once, through the local
// valkey-cli/redis-cli or the built-in prompt.
func (j *redisJourney) connect(t *testing.T) {
	read := j.tg.run(t, 4*time.Minute, "redis", "connect", j.cache, "--read-only", "--", "GET", "greeting")
	if read.exit != 0 || !strings.Contains(string(read.stdout), "hello") {
		t.Fatalf("redis connect --read-only GET greeting (exit %d): %q %s", read.exit, read.stdout, read.problem())
	}
	write := j.tg.run(t, 4*time.Minute, "redis", "connect", j.cache, "--read-only", "--", "SET", "greeting", "changed")
	if !strings.Contains(string(write.stdout)+string(write.stderr), "NOPERM") {
		t.Fatalf("read-only SET was not refused (exit %d): %q %q", write.exit, write.stdout, write.stderr)
	}
	j.expectKept(t, "after a refused read-only write")
}

// parkAndWake parks the cache and reads through it: the next connection
// wakes it from its memory snapshot with the data in place.
func (j *redisJourney) parkAndWake(t *testing.T) {
	j.tg.ok(t, 2*time.Minute, "app", "park", j.cache)
	waitParked(t, j.tg, j.cache)
	j.expectKept(t, "after park and wake")
}

func (j *redisJourney) restart(t *testing.T) {
	j.tg.ok(t, 2*time.Minute, "redis", "restart", j.cache)
	j.expectKept(t, "after restart")
}

// resize grows the cache: a new VM copies the data from the running one
// before it serves, so the data is kept and the new size is in force.
func (j *redisJourney) resize(t *testing.T) {
	res := j.tg.ok(t, 3*time.Minute, "redis", "resize", j.cache, "--memory", "96")
	doc := object(t, res.stdout)
	if num(doc, "cache.memory_mb") != 96 || str(doc, "deployment_id") == "" {
		t.Fatalf("redis resize returned an unexpected change: %s", compact(doc))
	}
	want := "maxmemory:" + strconv.Itoa(96<<20)
	// The whole handoff (build, prime, copy, cutover) bounds this wait. On
	// prod it reached live 24 s after the resize; a gradual rollout kept the
	// old VM serving for 7m40s, past the handoff's 300 s write pause
	// (2026-11-23), so a handoff slower than 3 minutes fails.
	eventually(t, "the cache runs at 96 MB", 3*time.Minute, 5*time.Second, func() (bool, string) {
		replies, problem := j.try("INFO memory")
		if problem != "" {
			return false, problem
		}
		return strings.Contains(replies[0], want+"\r\n"), "no " + want + " yet"
	})
	j.expectKept(t, "after resize")
}

// exportImport dumps the cache to an RDB file (`gregale redis export`),
// changes the data, and loads the file back (`gregale redis import`): an
// import into a cache that holds keys is refused without --merge or
// --replace, and --replace brings back exactly the exported data.
func (j *redisJourney) exportImport(t *testing.T) {
	// A check runs even after an earlier one failed; start from known data
	// so a failure here is about export and import.
	j.expectKept(t, "before export")
	dump := filepath.Join(t.TempDir(), "cache.rdb")
	j.tg.ok(t, 4*time.Minute, "redis", "export", j.cache, "--output", dump)
	b, err := os.ReadFile(dump)
	// Valkey 9 (RDB 80+) writes a VALKEY header, older ones REDIS.
	if err != nil || (!strings.HasPrefix(string(b), "REDIS") && !strings.HasPrefix(string(b), "VALKEY")) {
		t.Fatalf("redis export wrote no RDB file (%v, %d bytes)", err, len(b))
	}
	got := j.redis(t, "change the data", "SET greeting gone", "DEL counter", "SET extra 1")
	// The batch is retried while the cache settles, so a retry may find
	// counter already deleted.
	if got[0] != "+OK\r\n" || (got[1] != ":1\r\n" && got[1] != ":0\r\n") || got[2] != "+OK\r\n" {
		t.Fatalf("change the data: %q", got)
	}
	refused := j.tg.run(t, 4*time.Minute, "redis", "import", j.cache, dump)
	if refused.exit == 0 || !strings.Contains(string(refused.stdout)+string(refused.stderr), "--merge") {
		t.Fatalf("import into a cache with keys was not refused (exit %d): %q %s", refused.exit, refused.stdout, refused.problem())
	}
	j.tg.ok(t, 4*time.Minute, "redis", "import", j.cache, dump, "--replace", "--yes")
	j.expectKept(t, "after import --replace")
	if got := j.redis(t, "after import --replace", "EXISTS extra"); got[0] != ":0\r\n" {
		t.Fatalf("import --replace kept a key the dump did not have: EXISTS extra = %q", got[0])
	}
}

// expectKept reads both keys the write step set.
func (j *redisJourney) expectKept(t *testing.T, step string) {
	got := j.redis(t, step, "GET greeting", "GET counter")
	if got[0] != "$5\r\nhello\r\n" || got[1] != "$2\r\n42\r\n" {
		t.Fatalf("%s: %q, want greeting=hello and counter=42 kept", step, got)
	}
}

// redis runs commands through the probe app, retrying while the app or the
// cache wakes or switches VMs.
func (j *redisJourney) redis(t *testing.T, step string, cmds ...string) []string {
	t.Helper()
	var replies []string
	eventually(t, step, 5*time.Minute, 5*time.Second, func() (bool, string) {
		got, problem := j.try(cmds...)
		replies = got
		return problem == "", problem
	})
	return replies
}

func (j *redisJourney) try(cmds ...string) ([]string, string) {
	r := get(j.base + "/redis?" + url.Values{"cmd": cmds}.Encode())
	if r.status != http.StatusOK {
		return nil, r.String()
	}
	var doc struct {
		Replies []string `json:"replies"`
	}
	if err := json.Unmarshal(r.body, &doc); err != nil || len(doc.Replies) != len(cmds) {
		return nil, "unexpected probe reply: " + r.String()
	}
	return doc.Replies, ""
}

func (j *redisJourney) cleanupCache(t *testing.T) {
	if j.deleted || (j.tg.keep && t.Failed()) {
		return
	}
	// Cleanups run last-in first-out, so the app (registered first) still
	// exists here, and a cache an app is bound to refuses its delete
	// (redis_cache_bound). Unbind first; every run leaked its cache before
	// (prod hunt 2026-11-28).
	if res := j.tg.run(t, time.Minute, "redis", "unbind", j.cache, "--app", j.app); res.exit != 0 && !strings.Contains(res.problem(), "not_found") {
		t.Logf("warning: cleanup could not unbind %s from %s (%s)", j.cache, j.app, res.problem())
	}
	if res := j.tg.run(t, 5*time.Minute, "redis", "delete", j.cache, "--yes"); res.exit != 0 && !strings.Contains(res.problem(), "not_found") {
		t.Logf("warning: cleanup could not delete the cache %s (%s); the next run's sweeper removes it", j.cache, res.problem())
	}
	j.deleted = true
}

// redisProbeSource copies testdata/redis-probe into a fresh directory, so
// its source digest is fixed and later runs hit the build cache.
func redisProbeSource(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join("testdata", "redis-probe")
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatalf("read redis probe source: %v", err)
	}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(src, e.Name()))
		if err != nil {
			t.Fatalf("read redis probe source: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, e.Name()), b, 0o644); err != nil {
			t.Fatalf("write redis probe source: %v", err)
		}
	}
	return dir
}
