// adr: 20261225120000
package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// serveFunctionMap answers a map() under `gregale dev --local` as the
// platform host does (POST v1/function-maps/<name> and
// v1/invocations/results); it reports whether rest was one of them.
func (s *devLocalServer) serveFunctionMap(w http.ResponseWriter, r *http.Request, rest string) bool {
	callerName, route, _ := strings.Cut(rest, "/")
	if r.Method != http.MethodPost {
		return false
	}
	if route == "v1/invocations/results" {
		s.serveFunctionResults(w, r, callerName)
		return true
	}
	name, ok := strings.CutPrefix(route, "v1/function-maps/")
	if !ok {
		return false
	}
	var target *localFunction
	if caller := s.byName[callerName]; caller != nil {
		target = s.byName[caller.Calls[name]]
	}
	if target == nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Function not callable",
			"function "+name+" is not one this function may call here; calls: apps are not served locally"))
		return true
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, api.FunctionMapBatchMaxBytes))
	var req api.FunctionMapRequest
	if err != nil || json.Unmarshal(body, &req) != nil || len(req.Inputs) == 0 || len(req.Inputs) > api.FunctionMapBatchMaxInputs {
		api.WriteProblem(w, api.ErrValidation(`body must be JSON {"inputs": [...]} with 1 to `+strconv.Itoa(api.FunctionMapBatchMaxInputs)+" inputs"))
		return true
	}
	path := r.URL.Query().Get("path")
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	out := api.FunctionMapResponse{InvocationIDs: make([]string, 0, len(req.Inputs))}
	for _, input := range req.Inputs {
		call := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(nil))
		call.Header = r.Header.Clone()
		call.Header.Del("Content-Length")
		out.InvocationIDs = append(out.InvocationIDs, s.startSend(target, callerName, call, input, nil))
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(out)
	return true
}

func (s *devLocalServer) serveFunctionResults(w http.ResponseWriter, r *http.Request, callerName string) {
	var req api.FunctionResultsRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 64*api.FunctionMapResultsMaxIDs)).Decode(&req); err != nil {
		api.WriteProblem(w, api.ErrValidation(`body must be JSON {"invocation_ids": [...]}`))
		return
	}
	wait, _ := strconv.Atoi(r.URL.Query().Get("wait"))
	deadline := time.Now().Add(time.Duration(min(max(wait, 0), 30)) * time.Second)
	for {
		out := s.invocations.finished(callerName, req.InvocationIDs)
		if len(out.Results) > 0 || len(out.Missing) > 0 || !time.Now().Before(deadline) || r.Context().Err() != nil {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(out)
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (d *devLocalInvocations) finished(sender string, ids []string) api.FunctionResultsResponse {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := api.FunctionResultsResponse{Results: []api.FunctionInvocationStatus{}}
	for _, id := range ids {
		switch inv := d.byID[id]; {
		case inv == nil || inv.sender != sender:
			out.Missing = append(out.Missing, id)
		case inv.status.Done:
			out.Results = append(out.Results, inv.status)
		}
	}
	return out
}
