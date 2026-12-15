package journeys

import (
	"bytes"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

// prefixJobScript uppercases each task's input object into out/, reading and
// writing through the run-scoped credential the AWS CLI finds on its own
// (AWS_CONTAINER_CREDENTIALS_FULL_URI, AWS_ENDPOINT_URL_S3). It also tries to
// write outside out/, which the credential must refuse. An input that reads
// "fail" fails its task, so replay has something to rerun.
const prefixJobScript = `set -eu
mkdir -p ~/.aws && printf '[default]\ns3 =\n  addressing_style = path\n' > ~/.aws/config
export AWS_REQUEST_CHECKSUM_CALCULATION=when_required AWS_RESPONSE_CHECKSUM_VALIDATION=when_required
aws s3 cp "s3://$GREGALE_INPUT_BUCKET/$GREGALE_INPUT_KEY" /tmp/in
if grep -qx fail /tmp/in; then echo "failing $GREGALE_INPUT_KEY"; exit 3; fi
tr a-z A-Z < /tmp/in > /tmp/out
name=$(basename "$GREGALE_INPUT_KEY")
aws s3 cp /tmp/out "s3://$GREGALE_INPUT_BUCKET/${GREGALE_OUTPUT_PREFIX}${name}"
if aws s3 cp /tmp/out "s3://$GREGALE_INPUT_BUCKET/escaped/${name}" 2>/dev/null; then echo "WROTE OUTSIDE THE OUTPUT PREFIX"; fi
echo "done ${name}"`

// TestJobOverBucketPrefix is a customer's jobs-over-a-prefix journey (a
// preview, capability job-object-prefix-runs): put objects under in/ of a
// bucket, run a job over the prefix with a key filter, a skip-if-exists
// template and an output prefix, and check each selected object became one
// task that read its input and wrote only under out/. A second run finds
// every output present and starts no task. A failed input is replayed after
// it is fixed, and a job that stores its prefix incrementally lists only the
// objects written since its last successful run (ADR-20261215090000, the
// beta gate).
func TestJobOverBucketPrefix(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	key := tg.scopedKey(t, "prefix-jobs")
	b := &journeyBucket{app: tg.app(t, "prefix-jobs")}
	job := tg.slug("prefix-job")
	t.Cleanup(func() {
		if tg.keep && t.Failed() {
			return
		}
		if res := tg.run(t, time.Minute, "job", "delete", job); res.exit != 0 && !strings.Contains(res.problem(), "not_found") {
			t.Logf("warning: cleanup could not delete job %s (%s)", job, res.problem())
		}
		tg.removeBucket(t, key, b)
	})
	var client *s3.Client
	runArgs := []string{"job", "run", job, "--prefix", b.app + "/" + objectBucket + "/in/", "--match", "*.txt",
		"--skip-if-exists", "out/{stem}.txt", "--output-prefix", "out/", "--wait", "--wait-timeout", "12m"}

	s := newStory(t)
	if !s.step("bucket_with_inputs", func(t *testing.T) {
		tg.addBucket(t, b)
		client = s3Client(tg.mintS3Credential(t, key, b))
		for k, body := range map[string]string{
			"in/a.txt": "alpha\n", "in/b.txt": "bravo\n", "in/c.bin": "not matched\n", "out/b.txt": "ALREADY DONE\n",
		} {
			putJourneyObject(t, client, k, body)
		}
	}) {
		return
	}
	if !s.step("create_job", func(t *testing.T) {
		tg.ok(t, 3*time.Minute, "job", "create", job, "--image", "amazon/aws-cli:2.22.35", "--", "/bin/sh", "-c", prefixJobScript)
	}) {
		return
	}
	if !s.step("run_over_prefix", func(t *testing.T) {
		res := tg.run(t, 15*time.Minute, runArgs...)
		switch code := res.problemCode(); code {
		case "job_prefix_unavailable", "capability_not_released":
			t.Skipf("jobs over a bucket prefix are not available to this account: %s", res.problem())
		}
		if res.exit != 0 {
			t.Fatalf("job run over the prefix failed (exit %d): %s", res.exit, tg.redact(res.problem()))
		}
		run := latestJobRun(t, tg, key, job)
		if got := str(run, "aggregate_status"); got != "succeeded" {
			t.Fatalf("the prefix run ended %s, want succeeded: %s", got, compact(run))
		}
		listing := field(run, "input_listing")
		if str(listing, "status") != "listed" || str(listing, "selected") != "1" || str(listing, "skipped_existing") != "1" || str(listing, "tasks") != "1" {
			t.Fatalf("the listing should select in/a.txt alone (in/b.txt has its output, in/c.bin does not match): %s", compact(listing))
		}
	}) {
		return
	}
	s.check("task_wrote_its_output", func(t *testing.T) {
		if got := getObject(t, client, "out/a.txt"); string(got) != "ALPHA\n" {
			t.Fatalf("out/a.txt is %q, want %q", got, "ALPHA\n")
		}
		if got := getObject(t, client, "out/b.txt"); string(got) != "ALREADY DONE\n" {
			t.Fatalf("the skipped object's output changed to %q", got)
		}
	})
	s.check("credential_writes_only_under_output_prefix", func(t *testing.T) {
		_, err := client.HeadObject(opContext(t), &s3.HeadObjectInput{Bucket: aws.String(objectBucket), Key: aws.String("escaped/a.txt")})
		var missing *types.NotFound
		if !errors.As(err, &missing) {
			t.Fatalf("the task's credential wrote outside out/ (HEAD escaped/a.txt: %v)", err)
		}
		doc := object(t, tg.ok(t, time.Minute, "job", "logs", job, "latest", "0").stdout)
		if logs := str(doc, "log_content"); strings.Contains(logs, "WROTE OUTSIDE") || !strings.Contains(logs, "done a.txt") {
			t.Fatalf("the task's output does not show a refused write and a finished task: %q", tail(logs, 600))
		}
	})
	s.check("rerun_skips_done_outputs", func(t *testing.T) {
		tg.ok(t, 5*time.Minute, runArgs...)
		run := latestJobRun(t, tg, key, job)
		listing := field(run, "input_listing")
		if str(listing, "status") != "empty" || str(listing, "tasks") != "0" || str(run, "aggregate_status") != "succeeded" {
			t.Fatalf("a rerun with every output present should start no task: %s", compact(run))
		}
	})
	if !s.step("replay_reruns_failed_input", func(t *testing.T) {
		putJourneyObject(t, client, "in/d.txt", "fail\n")
		tg.run(t, 15*time.Minute, runArgs...) // fails on purpose
		failed := latestJobRun(t, tg, key, job)
		if str(failed, "aggregate_status") != "failed" || str(field(failed, "input_listing"), "tasks") != "1" {
			t.Fatalf("the run over in/d.txt should fail its one task: %s", compact(failed))
		}
		putJourneyObject(t, client, "in/d.txt", "delta\n")
		tg.ok(t, 15*time.Minute, "job", "replay", job, str(failed, "id"), "--wait", "--wait-timeout", "12m")
		replay := latestJobRun(t, tg, key, job)
		if str(replay, "id") == str(failed, "id") || str(replay, "aggregate_status") != "succeeded" {
			t.Fatalf("the replay should be a new run that succeeds: %s", compact(replay))
		}
		if got := getObject(t, client, "out/d.txt"); string(got) != "DELTA\n" {
			t.Fatalf("out/d.txt after the replay is %q, want %q", got, "DELTA\n")
		}
	}) {
		return
	}
	s.check("incremental_run_lists_only_new_objects", func(t *testing.T) {
		tg.ok(t, time.Minute, "job", "update", job, "--input-prefix", b.app+"/"+objectBucket+"/in/", "--match", "*.txt",
			"--skip-if-exists", "out/{stem}.txt", "--output-prefix", "out/", "--incremental")
		putJourneyObject(t, client, "in/e.txt", "echo\n")
		tg.ok(t, 15*time.Minute, "job", "run", job, "--wait", "--wait-timeout", "12m")
		first := latestJobRun(t, tg, key, job)
		if str(first, "aggregate_status") != "succeeded" || str(field(first, "input_listing"), "selected") != "1" {
			t.Fatalf("the first stored-prefix run should process in/e.txt alone: %s", compact(first))
		}
		// Without the checkpoint, in/a.txt would be selected again once its
		// output is gone; incrementally only in/f.txt is new.
		if _, err := client.DeleteObject(opContext(t), &s3.DeleteObjectInput{Bucket: aws.String(objectBucket), Key: aws.String("out/a.txt")}); err != nil {
			t.Fatalf("DeleteObject out/a.txt: %v", err)
		}
		putJourneyObject(t, client, "in/f.txt", "foxtrot\n")
		tg.ok(t, 15*time.Minute, "job", "run", job, "--wait", "--wait-timeout", "12m")
		next := latestJobRun(t, tg, key, job)
		if str(next, "aggregate_status") != "succeeded" || str(field(next, "input_listing"), "selected") != "1" {
			t.Fatalf("the incremental run should select in/f.txt alone: %s", compact(next))
		}
		if got := getObject(t, client, "out/f.txt"); string(got) != "FOXTROT\n" {
			t.Fatalf("out/f.txt is %q, want %q", got, "FOXTROT\n")
		}
		_, err := client.HeadObject(opContext(t), &s3.HeadObjectInput{Bucket: aws.String(objectBucket), Key: aws.String("out/a.txt")})
		var missing *types.NotFound
		if !errors.As(err, &missing) {
			t.Fatalf("the incremental run reprocessed in/a.txt (HEAD out/a.txt: %v)", err)
		}
	})
}

func putJourneyObject(t *testing.T, client *s3.Client, key, body string) {
	t.Helper()
	if _, err := client.PutObject(opContext(t), &s3.PutObjectInput{
		Bucket: aws.String(objectBucket), Key: aws.String(key), Body: bytes.NewReader([]byte(body)),
	}); err != nil {
		t.Fatalf("PutObject %q: %v", key, err)
	}
}

// latestJobRun returns the job's newest run through the API.
func latestJobRun(t *testing.T, tg *target, key, job string) map[string]any {
	t.Helper()
	r := tg.apiCall(http.MethodGet, "/v1/jobs/"+job+"/runs?limit=20", nil, key)
	docs, err := decodeObjects(r.body)
	if r.status != http.StatusOK || err != nil || len(docs) != 1 {
		t.Fatalf("list runs of %s: HTTP %d %s", job, r.status, apiProblem(r))
	}
	runs, _ := field(docs[0], "runs").([]any)
	if len(runs) == 0 {
		t.Fatalf("job %s has no run: %s", job, compact(docs[0]))
	}
	run, _ := runs[0].(map[string]any)
	return run
}
