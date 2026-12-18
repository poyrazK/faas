package sched

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// errJobPrefixAPIUnset refuses a prefix task on a scheduler that has no
// public API to hand it: the task could not fetch its objects or keys.
var errJobPrefixAPIUnset = errors.New("sched: prefix run task needs GREGALE_API_URL")

// errJobPrefixNotListed refuses a task of a prefix run whose listing has not
// been marked listed; the dispatch tick normally holds such tasks back.
var errJobPrefixNotListed = errors.New("sched: prefix run listing has not finished")

// jobPrefixListingPending reports whether runID is a prefix run whose
// listing has not been marked listed. The lister creates the run just
// before it marks the listing listed, so a task seen in between waits
// rather than start without its objects. A failed lookup also waits.
func (e *Engine) jobPrefixListingPending(ctx context.Context, runID string) bool {
	st, ok := e.store.(state.JobPrefixRunStore)
	if !ok {
		return false
	}
	l, err := st.JobPrefixListingForDispatch(ctx, runID)
	if errors.Is(err, state.ErrNotFound) {
		return false
	}
	return err != nil || l.Status != state.JobPrefixListingListed
}

// jobPrefixDispatchEnv is the environment of a prefix run's task
// (ADR-20261211103408 §5): where its objects and its run-scoped
// credential are, through the AWS container credentials protocol, and the
// capability that fetches them, bound to this attempt. Nil for other runs.
func (e *Engine) jobPrefixDispatchEnv(ctx context.Context, runID string, taskIndex int, instanceID, lease string) (map[string]string, error) {
	st, ok := e.store.(state.JobPrefixRunStore)
	if !ok {
		return nil, nil
	}
	l, err := st.JobPrefixListingForDispatch(ctx, runID)
	if errors.Is(err, state.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if l.Status != state.JobPrefixListingListed {
		return nil, errJobPrefixNotListed
	}
	if e.publicAPIURL == "" {
		return nil, errJobPrefixAPIUnset
	}
	objects, err := st.JobRunObjectsForTask(ctx, runID, taskIndex)
	if err != nil {
		return nil, err
	}
	base := strings.TrimRight(e.publicAPIURL, "/") + "/v1/runtime/job-runs/" + runID + "/tasks/" + strconv.Itoa(taskIndex)
	env := map[string]string{
		// AWS SDKs read the credential through guest-init's loopback route,
		// which forwards to the public URL: botocore refuses a non-loopback
		// container credentials host (ADR-20261211103408 amendment 3).
		"AWS_CONTAINER_CREDENTIALS_FULL_URI": api.JobPrefixTaskCredentialsEndpoint,
		api.JobPrefixTaskCredentialsURLEnv:   base + "/object-credentials",
		"AWS_CONTAINER_AUTHORIZATION_TOKEN":  state.JobPrefixTaskCapability(runID, taskIndex, instanceID, lease),
		"AWS_ENDPOINT_URL_S3":                l.Endpoint,
		"AWS_REGION":                         l.Region,
		"AWS_DEFAULT_REGION":                 l.Region,
		"GREGALE_INPUT_BUCKET":               l.BucketName,
		"GREGALE_INPUT_PREFIX":               l.Spec.Prefix,
		"GREGALE_INPUT_OBJECTS_URL":          base + "/objects",
		"GREGALE_INPUT_COUNT":                strconv.Itoa(len(objects)),
	}
	if l.Spec.OutputPrefix != "" {
		env["GREGALE_OUTPUT_PREFIX"] = l.Spec.OutputPrefix
	}
	if l.Spec.PerTask == 1 && len(objects) == 1 {
		env["GREGALE_INPUT_KEY"] = objects[0].Key
		if objects[0].VersionID != "" {
			env["GREGALE_INPUT_VERSION_ID"] = objects[0].VersionID
		}
	}
	return env, nil
}
