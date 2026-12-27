package sharedruntime

import (
	"encoding/json"
	"errors"
)

// NextDeploymentIDEnv makes Next.js send its value as x-deployment-id (page
// data, server actions) and ?dpl= (files) on its own requests.
const NextDeploymentIDEnv = "NEXT_DEPLOYMENT_ID"

// nextDeploymentIDMinMajor is the first major version whose stable config
// reads NextDeploymentIDEnv.
const nextDeploymentIDMinMajor = 14

// ErrNotNextBuild reports a plan or package that does not build Next.js.
var ErrNotNextBuild = errors.New("not a Next.js build")

// readsDeploymentID reports whether the app builds with a Next.js that reads
// NextDeploymentIDEnv. A version that names no number, such as "latest" or
// "catalog:", counts: an older Next.js ignores the variable.
func (p nextPackage) readsDeploymentID() bool {
	spec, ok := p.Dependencies["next"]
	if !ok {
		spec, ok = p.DevDependencies["next"]
	}
	major := nextMajor(spec)
	return ok && (major == 0 || major >= nextDeploymentIDMinMajor)
}

// StampNextDeploymentID sets NextDeploymentIDEnv in a Railpack plan's build
// step and in the image it deploys (ADR-20261225160000). Next compiles the
// value into the browser's code and reads it again when the server starts,
// and the two must agree. A value the app sets itself is kept.
func StampNextDeploymentID(planJSON, packageJSON []byte, id string) ([]byte, error) {
	var pkg nextPackage
	if err := json.Unmarshal(packageJSON, &pkg); err != nil || id == "" || !pkg.readsDeploymentID() {
		return nil, ErrNotNextBuild
	}
	var plan map[string]any
	if err := json.Unmarshal(planJSON, &plan); err != nil || plan == nil {
		return nil, errors.New("invalid Railpack plan")
	}
	var build map[string]any
	steps, _ := plan["steps"].([]any)
	for _, raw := range steps {
		if step, ok := raw.(map[string]any); ok && step["name"] == "build" {
			build = step
		}
	}
	deploy, _ := plan["deploy"].(map[string]any)
	if build == nil || deploy == nil {
		return nil, ErrNotNextBuild
	}
	buildEnv, err := objectField(build, "variables")
	if err != nil {
		return nil, err
	}
	deployEnv, err := objectField(deploy, "variables")
	if err != nil {
		return nil, err
	}
	_, inBuild := buildEnv[NextDeploymentIDEnv]
	_, inDeploy := deployEnv[NextDeploymentIDEnv]
	if inBuild || inDeploy {
		return nil, ErrNotNextBuild
	}
	buildEnv[NextDeploymentIDEnv], deployEnv[NextDeploymentIDEnv] = id, id
	return json.Marshal(plan)
}
