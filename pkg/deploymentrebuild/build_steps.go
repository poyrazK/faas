package deploymentrebuild

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/buildprogress"
	"github.com/onebox-faas/faas/pkg/safetext"
	"github.com/onebox-faas/faas/pkg/state"
)

func readBuildSteps(ctx context.Context, client *api.Client, out *Watch) {
	if out.BuildStatus != string(state.BuildRunning) && out.BuildStatus != string(state.BuildFailed) {
		return
	}
	const rows, maxBytes = 80, 128 << 10
	read, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	body, err := client.StreamDeploymentBuildLogs(read, out.DeploymentID, out.BuildID, rows)
	if err != nil {
		return
	}
	defer func() { _ = body.Close() }()
	decoder := api.NewDecoder(io.LimitReader(body, maxBytes))
	decoder.SetCloseFn(body.Close)
	defer func() { _ = decoder.Close() }()
	var lines []string
	for {
		select {
		case <-read.Done():
			return
		case event, ok := <-decoder.Events():
			if !ok || event.Event == "end" {
				out.Observation.Step = boundedStep(buildprogress.LatestStep(lines))
				if out.BuildStatus == string(state.BuildFailed) {
					out.Observation.FailedStep = boundedStep(buildprogress.FirstFailedStep(lines))
				}
				return
			}
			var line api.LogEvent
			if event.Event == "log" && json.Unmarshal([]byte(event.Data), &line) == nil {
				lines = append(lines, strings.Split(line.Line, "\n")...)
			}
		}
	}
}

func boundedStep(value string) string {
	return safetext.Truncate(value, api.BuildTimingStepNameMaxBytes)
}
