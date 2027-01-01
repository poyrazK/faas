package api

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Visual checks (ADR-20261229210000): pictures of an app's pages in the
// serving release and in a new one, and what differs between them.

// States of a release's visual check.
const (
	VisualCheckPending   = "pending"
	VisualCheckFirst     = "first"
	VisualCheckUnchanged = "unchanged"
	VisualCheckChanged   = "changed"
	VisualCheckFailed    = "failed"
)

// Pictures a checked page may have.
const (
	VisualPictureBefore     = "before"
	VisualPictureAfter      = "after"
	VisualPictureDifference = "difference"
)

// VisualCheckSettings is what is checked when an app is released.
type VisualCheckSettings struct {
	App     string   `json:"app"`
	Enabled bool     `json:"enabled"`
	Paths   []string `json:"paths"`
	Width   int      `json:"width,omitempty"`
	// MaxDifferencePercent is the share of a page that may differ before the
	// page counts as changed.
	MaxDifferencePercent float64 `json:"max_difference_percent"`
	// Hold keeps a changed release in its first canary stage until someone
	// accepts it.
	Hold      bool       `json:"hold"`
	EnabledAt *time.Time `json:"enabled_at,omitempty"`
	UpdatedBy string     `json:"updated_by,omitempty"`
}

// SetVisualCheckRequest turns the check on or replaces its settings.
type SetVisualCheckRequest struct {
	Paths []string `json:"paths"`
	// Width is the browser's width in CSS pixels; 0 means the default.
	Width                int      `json:"width,omitempty"`
	MaxDifferencePercent *float64 `json:"max_difference_percent,omitempty"`
	Hold                 bool     `json:"hold,omitempty"`
}

// Normalize checks r and fills in its defaults. maxDifference is in
// hundredths of a percent.
func (r *SetVisualCheckRequest) Normalize() (maxDifference int, err error) {
	if len(r.Paths) == 0 || len(r.Paths) > VisualCheckPathsMax {
		return 0, fmt.Errorf("paths must name 1 to %d pages, such as \"/\" or \"/pricing\"", VisualCheckPathsMax)
	}
	for i, p := range r.Paths {
		if err := validVisualCheckPath(p); err != nil {
			return 0, err
		}
		if slices.Contains(r.Paths[:i], p) {
			return 0, fmt.Errorf("paths names %q twice", p)
		}
	}
	if r.Width == 0 {
		r.Width = VisualCheckWidthDefault
	}
	if r.Width < VisualCheckWidthMin || r.Width > VisualCheckWidthMax {
		return 0, fmt.Errorf("width must be between %d and %d", VisualCheckWidthMin, VisualCheckWidthMax)
	}
	if r.MaxDifferencePercent == nil {
		return VisualCheckMaxDifferenceDefault, nil
	}
	p := *r.MaxDifferencePercent
	if math.IsNaN(p) || p < 0 || p > 100 {
		return 0, errors.New("max_difference_percent must be between 0 and 100")
	}
	return int(math.Round(p * 100)), nil
}

func validVisualCheckPath(p string) error {
	u, err := url.ParseRequestURI(p)
	if err != nil || !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || u.Host != "" || strings.ContainsAny(p, "#\\ ") {
		return fmt.Errorf("%q is not a page of the app; give a path such as /pricing", p)
	}
	if len(p) > VisualCheckPathMaxBytes {
		return fmt.Errorf("a path may be at most %d bytes", VisualCheckPathMaxBytes)
	}
	return nil
}

// VisualCheck is one release's result.
type VisualCheck struct {
	DeploymentID string `json:"deployment_id"`
	App          string `json:"app"`
	State        string `json:"state"`
	// Detail is why the check failed or is tried again.
	Detail string `json:"detail,omitempty"`
	// BaseDeploymentID is the release it was compared with.
	BaseDeploymentID     string            `json:"base_deployment_id,omitempty"`
	Width                int               `json:"width"`
	MaxDifferencePercent float64           `json:"max_difference_percent"`
	Pages                []VisualCheckPage `json:"pages"`
	// Holding is true while the release takes no more traffic because of
	// this check.
	Holding       bool       `json:"holding"`
	FinishedAt    *time.Time `json:"finished_at,omitempty"`
	AcceptedAt    *time.Time `json:"accepted_at,omitempty"`
	AcceptedBy    string     `json:"accepted_by,omitempty"`
	AcceptComment string     `json:"accept_comment,omitempty"`
}

// VisualCheckPage is one page's result.
type VisualCheckPage struct {
	Path  string `json:"path"`
	State string `json:"state"`
	// Note says what is not visible in the pictures, such as another status.
	Note string `json:"note,omitempty"`
	// ChangedPercent is absent when the pictures were not compared.
	ChangedPercent *float64 `json:"changed_percent,omitempty"`
	StatusBefore   int      `json:"status_before,omitempty"`
	StatusAfter    int      `json:"status_after,omitempty"`
	// Pictures are the ones kept: before, after and difference. Read one at
	// /v1/deployments/{id}/visual-check/pages/{page}/{picture}, where page
	// counts from 1.
	Pictures []string `json:"pictures"`
}

// AcceptVisualCheckRequest lets a held release go on.
type AcceptVisualCheckRequest struct {
	Comment string `json:"comment,omitempty"`
}

// Validate checks the request.
func (r AcceptVisualCheckRequest) Validate() error {
	if len(r.Comment) > VisualCheckCommentMaxBytes {
		return fmt.Errorf("comment may be at most %d bytes", VisualCheckCommentMaxBytes)
	}
	return nil
}

// ErrVisualCheckPending refuses more traffic for a release that waits for its
// visual check.
func ErrVisualCheckPending(release, state, detail string) *Problem {
	text, hint := release+" waits until its pages are compared with the serving release.", "The rollout continues by itself when nothing changed. See `gregale release visual`."
	switch state {
	case VisualCheckChanged:
		text, hint = release+" looks different from the serving release, and nobody has accepted it.", "Look at it with `gregale release visual`, then run it with --accept, or abort the rollout."
	case VisualCheckFailed:
		text, hint = release+"'s pages could not be compared with the serving release: "+strings.TrimSuffix(detail, ".")+".", "Look at the pages yourself, then run `gregale release visual` with --accept, or abort the rollout."
	}
	return NewProblem(http.StatusConflict, CodeVisualCheckRequired, "Release waiting for its visual check", text).
		WithHint(hint).WithDocs(docsBase + "/visual-checks")
}

func visualCheckSettingsPath(app string) string {
	return "/v1/apps/" + url.PathEscape(app) + "/visual-check"
}

func visualCheckPath(deploymentID string) string {
	return "/v1/deployments/" + url.PathEscape(deploymentID) + "/visual-check"
}

// GetVisualCheckSettings reads what is checked when app is released.
func (c *Client) GetVisualCheckSettings(ctx context.Context, app string) (VisualCheckSettings, error) {
	var out VisualCheckSettings
	return out, c.do(ctx, http.MethodGet, visualCheckSettingsPath(app), nil, &out)
}

// SetVisualCheckSettings turns the check on or replaces its settings.
func (c *Client) SetVisualCheckSettings(ctx context.Context, app string, req SetVisualCheckRequest) (VisualCheckSettings, error) {
	var out VisualCheckSettings
	return out, c.do(ctx, http.MethodPut, visualCheckSettingsPath(app), req, &out)
}

// DeleteVisualCheckSettings turns the check off.
func (c *Client) DeleteVisualCheckSettings(ctx context.Context, app string) error {
	return c.do(ctx, http.MethodDelete, visualCheckSettingsPath(app), nil, nil)
}

// GetVisualCheck reads a release's result.
func (c *Client) GetVisualCheck(ctx context.Context, deploymentID string) (VisualCheck, error) {
	var out VisualCheck
	return out, c.do(ctx, http.MethodGet, visualCheckPath(deploymentID), nil, &out)
}

// AcceptVisualCheck lets a held release go on.
func (c *Client) AcceptVisualCheck(ctx context.Context, deploymentID string, req AcceptVisualCheckRequest) (VisualCheck, error) {
	var out VisualCheck
	return out, c.do(ctx, http.MethodPost, visualCheckPath(deploymentID)+"/accept", req, &out)
}

// GetVisualCheckPicture reads one JPEG; page counts from 1.
func (c *Client) GetVisualCheckPicture(ctx context.Context, deploymentID string, page int, picture string) ([]byte, error) {
	var out []byte
	return out, c.doBytes(ctx, http.MethodGet, visualCheckPath(deploymentID)+"/pages/"+strconv.Itoa(page)+"/"+url.PathEscape(picture), nil, &out)
}

// ErrPlanVisualChecksNotAllowed refuses the check on a plan without sandbox
// browsers.
func ErrPlanVisualChecksNotAllowed(p Plan) *Problem {
	return NewProblem(http.StatusPaymentRequired, CodePlanVisualChecksNotAllowed, "Visual checks unavailable on this plan",
		fmt.Sprintf("the %s plan does not include sandbox browsers, which visual checks use; upgrade to Hobby or above.", p)).
		WithLimit(0, 1).WithDocs(docsBase + "/plans")
}
