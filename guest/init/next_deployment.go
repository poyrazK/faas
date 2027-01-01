package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sharedruntime"
)

// nextDeploymentHelperValue re-executes guest-init after `railpack prepare`
// to give a Next.js build its deployment ID (ADR-20261225160000).
const nextDeploymentHelperValue = "next-deployment-id"

func nextDeploymentBuild(m api.BuildManifest) bool {
	return m.NextDeploymentID != "" && !m.Function && m.DevWatchCommand == "" &&
		(m.Framework == api.FrameworkRailpackNode || m.Framework == api.FrameworkAuto)
}

// runNextDeploymentID stamps args[2] in the plan at args[0] for the app in
// args[1]. It never fails the build: without the stamp, old tabs still get
// their files, only not their page data and server actions.
func runNextDeploymentID(args []string) int {
	if len(args) != 3 {
		return 0
	}
	if err := stampNextDeploymentPlan(args[0], args[1], args[2]); err != nil && !errors.Is(err, sharedruntime.ErrNotNextBuild) {
		fmt.Fprintf(os.Stderr, "Next.js deployment ID not applied: %v\n", err)
	}
	return 0
}

func stampNextDeploymentPlan(planPath, workdir, id string) error {
	pkg, err := readSmallRegularFile(filepath.Join(workdir, "package.json"), nextStandaloneMaxPackageJSON)
	if err != nil {
		return sharedruntime.ErrNotNextBuild
	}
	plan, err := readSmallRegularFile(planPath, api.PublicBuildPlanMaxBytes)
	if err != nil {
		return fmt.Errorf("read Railpack plan: %w", err)
	}
	stamped, err := sharedruntime.StampNextDeploymentID(plan, pkg, id)
	if err != nil {
		return fmt.Errorf("stamp Railpack plan: %w", err)
	}
	return replaceRailpackPlan(planPath, stamped)
}
