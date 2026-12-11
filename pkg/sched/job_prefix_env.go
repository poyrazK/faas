package sched

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/state"
)

// errJobPrefixAPIUnset refuses a prefix task on a scheduler that has no
// public API to hand it: the task could not fetch its objects or keys.
var errJobPrefixAPIUnset = errors.New("sched: prefix run task needs GREGALE_API_URL")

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
	if e.publicAPIURL == "" {
		return nil, errJobPrefixAPIUnset
	}
	objects, err := st.JobRunObjectsForTask(ctx, runID, taskIndex)
	if err != nil {
		return nil, err
	}
	base := strings.TrimRight(e.publicAPIURL, "/") + "/v1/runtime/job-runs/" + runID + "/tasks/" + strconv.Itoa(taskIndex)
	env := map[string]string{
		"AWS_CONTAINER_CREDENTIALS_FULL_URI": base + "/object-credentials",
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
