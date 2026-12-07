package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

type PreviewRequestTrace struct {
	RequestID   string                `json:"request_id"`
	TraceID     string                `json:"trace_id"`
	Status      string                `json:"status"`
	Lookup      *PreviewRequestLookup `json:"lookup,omitempty"`
	EvidenceURL string                `json:"evidence_url,omitempty"`
}

type PreviewRequestLookup struct {
	App          string `json:"app"`
	WorkloadApp  string `json:"workload_app"`
	DeploymentID string `json:"deployment_id"`
	RequestID    string `json:"request_id"`
}

func (l PreviewRequestLookup) Validate() error {
	if !ValidAppSlug(l.App) || IsPreviewAppSlug(l.App) || !ValidAppSlug(l.WorkloadApp) || IsPreviewAppSlug(l.WorkloadApp) {
		return errors.New("production parent and workload app slugs are required")
	}
	if !ValidDeploymentResponseCheckID(l.DeploymentID) || !validPreviewCorrelationID(l.RequestID) {
		return errors.New("an exact deployment UUID and preview request ID are required")
	}
	return nil
}

func validPreviewCorrelationID(id string) bool {
	return len(id) == 32 && id != strings.Repeat("0", 32) && id == strings.ToLower(id) && opaqueRequestID(id)
}

// PreviewRequestEvidenceURL opens an exact retained request in the signed-in dashboard.
func PreviewRequestEvidenceURL(platformHost string, lookup PreviewRequestLookup) string {
	query := url.Values{"deployment_id": {lookup.DeploymentID}, "workload_app": {lookup.WorkloadApp}}
	link := url.URL{Scheme: "https", Host: platformHost,
		Path: "/dashboard/apps/" + lookup.App + "/preview-requests/" + lookup.RequestID, RawQuery: query.Encode()}
	return link.String()
}

// ParsePreviewRequestEvidenceURL treats the link as data. Callers serving the
// lookup must compare the hostname with their configured dashboard hostname.
func ParsePreviewRequestEvidenceURL(raw string) (string, PreviewRequestLookup, error) {
	invalid := errors.New("use an exact Gregale request evidence link")
	u, err := parsePreviewInspectionURL(raw)
	if err != nil || strings.ContainsRune(raw, '#') || u.RawPath != "" {
		return "", PreviewRequestLookup{}, invalid
	}
	parts := strings.Split(u.Path, "/")
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(parts) != 6 || parts[0] != "" || parts[1] != "dashboard" || parts[2] != "apps" ||
		parts[4] != "preview-requests" || len(query) != 2 || len(query["deployment_id"]) != 1 || len(query["workload_app"]) != 1 {
		return "", PreviewRequestLookup{}, invalid
	}
	lookup := PreviewRequestLookup{App: parts[3], RequestID: parts[5],
		DeploymentID: query.Get("deployment_id"), WorkloadApp: query.Get("workload_app")}
	if err := lookup.Validate(); err != nil {
		return "", PreviewRequestLookup{}, invalid
	}
	return strings.ToLower(u.Host), lookup, nil
}

func (r PreviewInspectionResult) matchesTrace(app string, expected bool) bool {
	if !expected {
		return r.Trace == nil
	}
	t := r.Trace
	if t == nil || !validPreviewCorrelationID(t.RequestID) || !validPreviewCorrelationID(t.TraceID) {
		return false
	}
	if t.Status == "unavailable" {
		return t.Lookup == nil && t.EvidenceURL == ""
	}
	want := PreviewRequestLookup{App: app, WorkloadApp: r.WorkloadApp, DeploymentID: r.DeploymentID, RequestID: t.RequestID}
	if t.Status != "captured" || t.Lookup == nil || t.Lookup.Validate() != nil || *t.Lookup != want {
		return false
	}
	if t.EvidenceURL != "" {
		_, lookup, err := ParsePreviewRequestEvidenceURL(t.EvidenceURL)
		return err == nil && lookup == want
	}
	return true
}

// PreviewRequestEvidence is a retained response observation and the bounded
// runtime logs correlated to its exact workload deployment.
type PreviewRequestEvidence struct {
	PreviewRequestLookup
	AppID         string                 `json:"app_id"`
	WorkloadAppID string                 `json:"workload_app_id"`
	TraceID       string                 `json:"trace_id"`
	CommitSHA     string                 `json:"commit_sha"`
	ObservedAt    time.Time              `json:"observed_at"`
	Method        string                 `json:"method"`
	HTTPStatus    int                    `json:"http_status"`
	LatencyMS     int                    `json:"latency_ms"`
	Logs          []DebugEvidenceLogLine `json:"logs"`
	LogsStatus    string                 `json:"logs_status"`
	LogsTruncated bool                   `json:"logs_truncated"`
}

func (c *Client) GetPreviewRequestEvidence(ctx context.Context, lookup PreviewRequestLookup) (PreviewRequestEvidence, error) {
	var out PreviewRequestEvidence
	if err := lookup.Validate(); err != nil {
		return out, err
	}
	query := url.Values{"deployment_id": {lookup.DeploymentID}, "workload_app": {lookup.WorkloadApp}}
	path := "/v1/apps/" + url.PathEscape(lookup.App) + "/debug/preview-requests/" + url.PathEscape(lookup.RequestID)
	if err := c.do(ctx, http.MethodGet, path+"?"+query.Encode(), nil, &out); err != nil {
		return PreviewRequestEvidence{}, err
	}
	if out.PreviewRequestLookup != lookup || !ValidDeploymentResponseCheckID(out.AppID) ||
		!ValidDeploymentResponseCheckID(out.WorkloadAppID) || !validPreviewCorrelationID(out.TraceID) {
		return PreviewRequestEvidence{}, errors.New("preview request evidence returned an invalid identity")
	}
	return out, nil
}

// PreviewRequestURLLookup accepts either a signed-in evidence link or a
// managed preview URL with a public request ID. Only the managed hostname
// is used in the latter case.
type PreviewRequestURLLookup struct {
	URL           string   `json:"url"`
	RequestID     string   `json:"request_id,omitempty"`
	AllowedAppIDs []string `json:"-"`
}

func (l PreviewRequestURLLookup) Host() (string, error) {
	if !validPreviewCorrelationID(l.RequestID) {
		return "", errors.New("a platform preview request ID is required")
	}
	host, _, err := (PreviewURLInspection{URL: l.URL, AllowedWorkloadAppIDs: l.AllowedAppIDs}).Target()
	return host, err
}

func (c *Client) GetPreviewRequestEvidenceByURL(ctx context.Context, lookup PreviewRequestURLLookup) (PreviewRequestEvidence, error) {
	var out PreviewRequestEvidence
	query := url.Values{"allowed_app_id": lookup.AllowedAppIDs}
	var exact PreviewRequestLookup
	if lookup.RequestID == "" {
		var err error
		_, exact, err = ParsePreviewRequestEvidenceURL(lookup.URL)
		if err != nil {
			return out, err
		}
		query.Set("url", lookup.URL)
	} else {
		host, err := lookup.Host()
		if err != nil {
			return out, err
		}
		query.Set("url", "https://"+host)
		query.Set("request_id", lookup.RequestID)
	}
	if err := c.do(ctx, http.MethodGet, "/v1/previews/request-evidence?"+query.Encode(), nil, &out); err != nil {
		return PreviewRequestEvidence{}, err
	}
	if (lookup.RequestID == "" && (out.PreviewRequestLookup != exact || out.TraceID == "")) ||
		(lookup.RequestID != "" && out.RequestID != lookup.RequestID) || out.PreviewRequestLookup.Validate() != nil ||
		!ValidDeploymentResponseCheckID(out.AppID) || !ValidDeploymentResponseCheckID(out.WorkloadAppID) ||
		out.TraceID != "" && !validPreviewCorrelationID(out.TraceID) ||
		len(lookup.AllowedAppIDs) != 0 && (!slices.Contains(lookup.AllowedAppIDs, out.AppID) || !slices.Contains(lookup.AllowedAppIDs, out.WorkloadAppID)) {
		return PreviewRequestEvidence{}, errors.New("preview request evidence returned an invalid identity")
	}
	return out, nil
}
