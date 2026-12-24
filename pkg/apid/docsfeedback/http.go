// Package docsfeedback takes reports about pages of the customer docs and
// lists them for operators (ADR-20261223190000).
package docsfeedback

import (
	"context"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/safetext"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	// maxBody holds the longest report in four-byte characters, escaped.
	maxBody = 32 << 10
	// window is what DocsFeedbackPerDay counts over.
	window        = 24 * time.Hour
	defaultWindow = 30 * 24 * time.Hour
)

var pagePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*(?:/[a-z0-9][a-z0-9_-]*)*$`)

// Store is what the routes need of state.DocsFeedbackStore.
type Store interface {
	RecordDocsFeedback(ctx context.Context, f state.DocsFeedback, since time.Time, limit int) (string, int, error)
	ListDocsFeedback(ctx context.Context, since time.Time, page string, limit int) ([]state.DocsFeedback, error)
}

// HTTP serves the docs feedback routes.
type HTTP struct {
	Store Store
	Now   func() time.Time
	Log   *slog.Logger
}

// Submit is POST /v1/docs/feedback.
func (h HTTP) Submit(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.DocsFeedbackRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, maxBody) {
		return
	}
	row, prob := parse(req)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	row.AccountID, row.CreatedAt = acct.ID, h.Now().UTC()
	id, used, err := h.Store.RecordDocsFeedback(r.Context(), row, row.CreatedAt.Add(-window), api.DocsFeedbackPerDay)
	if err != nil {
		h.Log.Warn("apid: record docs feedback", "account", acct.ID, "err", err)
		api.WriteProblem(w, api.ErrCapacity("could not store the docs report"))
		return
	}
	if id == "" {
		api.WriteProblem(w, api.ErrDocsFeedbackLimit(api.DocsFeedbackPerDay, used))
		return
	}
	httpkit.WriteJSON(w, http.StatusCreated, api.DocsFeedbackReceipt{ID: id, Page: row.Page, Section: row.Section, ReceivedAt: row.CreatedAt})
}

// parse checks a report and drops control characters from its text.
func parse(req api.DocsFeedbackRequest) (state.DocsFeedback, *api.Problem) {
	f := state.DocsFeedback{Page: strings.TrimSpace(req.Page), Section: strings.TrimSpace(safetext.Clean(req.Section)),
		Message: strings.TrimSpace(safetext.Clean(req.Feedback))}
	if utf8.RuneCountInString(f.Page) > api.DocsFeedbackPageMaxChars || !pagePattern.MatchString(f.Page) {
		return f, api.ErrValidation("page must be a docs page slug such as rollouts, at most " + strconv.Itoa(api.DocsFeedbackPageMaxChars) + " characters")
	}
	if n := utf8.RuneCountInString(f.Section); n > api.DocsFeedbackPageMaxChars {
		return f, tooLong("section", api.DocsFeedbackPageMaxChars, n)
	}
	if f.Message == "" {
		return f, api.ErrValidation("feedback must say what is wrong with the page")
	}
	if n := utf8.RuneCountInString(f.Message); n > api.DocsFeedbackMessageMaxChars {
		return f, tooLong("feedback", api.DocsFeedbackMessageMaxChars, n)
	}
	return f, nil
}

func tooLong(field string, limit, n int) *api.Problem {
	return api.ErrValidation(field+" is too long: "+strconv.Itoa(n)+" characters, at most "+strconv.Itoa(limit)).WithLimit(int64(limit), int64(n))
}

// List is GET /v1/admin/docs-feedback: reports from the last `since` (default
// 30 days), newest first.
func (h HTTP) List(w http.ResponseWriter, r *http.Request, _ state.Account) {
	since, limit, page, prob := parseList(r)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	rows, err := h.Store.ListDocsFeedback(r.Context(), h.Now().UTC().Add(-since), page, limit+1)
	if err != nil {
		h.Log.Warn("apid: list docs feedback", "err", err)
		api.WriteProblem(w, api.ErrCapacity("could not list docs feedback"))
		return
	}
	out := api.DocsFeedbackList{Items: []api.DocsFeedbackItem{}, Truncated: len(rows) > limit}
	for _, row := range rows[:min(limit, len(rows))] {
		out.Items = append(out.Items, api.DocsFeedbackItem{ID: row.ID, AccountID: row.AccountID, Page: row.Page,
			Section: row.Section, Feedback: row.Message, ReceivedAt: row.CreatedAt})
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func parseList(r *http.Request) (since time.Duration, limit int, page string, prob *api.Problem) {
	q := r.URL.Query()
	since, limit, page = defaultWindow, api.DocsFeedbackListDefaultLimit, strings.TrimSpace(q.Get("page"))
	if v := q.Get("since"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 || d > api.DocsFeedbackRetention {
			return 0, 0, "", api.ErrValidation("since must be a duration such as 24h, at most " + strconv.Itoa(int(api.DocsFeedbackRetention.Hours())) + "h")
		}
		since = d
	}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > api.DocsFeedbackListMaxLimit {
			return 0, 0, "", api.ErrValidation("limit must be between 1 and " + strconv.Itoa(api.DocsFeedbackListMaxLimit))
		}
		limit = n
	}
	if page != "" && !pagePattern.MatchString(page) {
		return 0, 0, "", api.ErrValidation("page must be a docs page slug such as rollouts")
	}
	return since, limit, page, nil
}
