package apidserver

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) streamExactBuildLogs(w http.ResponseWriter, r *http.Request, deploymentID, rawBuildID string, beforeSeq int64, limit int) {
	follow := r.URL.Query().Get("follow")
	if !api.ValidDeploymentResponseCheckID(rawBuildID) || follow != "" && follow != "0" {
		api.WriteProblem(w, api.ErrValidation("supply an exact build ID and use snapshot mode for build logs"))
		return
	}
	store, ok := s.store.(state.ExactBuildLogStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("exact build logs are unavailable"))
		return
	}
	buildID := uuid.MustParse(rawBuildID).String()
	page, err := store.ReadExactBuildLogs(r.Context(), deploymentID, buildID, beforeSeq, limit)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			s.notFound(w, "logs could not be attributed to this deployment and build")
		} else {
			s.log.Warn("read exact build logs", "deployment_id", deploymentID, "build_id", buildID, "err", err)
			api.WriteProblem(w, api.ErrCapacity("could not read exact build logs"))
		}
		return
	}
	w.Header().Set(api.DeploymentBuildLogsIDHeader, buildID)
	w, _, cancel := startSSEStream(w, r)
	defer cancel()
	flusher, _ := w.(http.Flusher)
	for i := len(page) - 1; i >= 0; i-- {
		writeLogEvent(w, flusher, page[i])
	}
	_, _ = fmt.Fprint(w, "event: end\ndata: {}\n\n")
}
