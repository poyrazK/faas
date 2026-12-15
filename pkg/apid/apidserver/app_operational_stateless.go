package apidserver

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	// appOperationalStatelessWindow is how far back the operational summary
	// looks for local-disk writes, the same day the OOM check covers.
	appOperationalStatelessWindow = 24 * time.Hour
	// appOperationalStatelessRows bounds the advisory rows one summary reads.
	appOperationalStatelessRows = 50
	// appOperationalStatelessPaths is how many written paths the message names.
	appOperationalStatelessPaths = 3
	// appOperationalStatelessPathRunes caps one path in the message: guest
	// file names are the customer's and can be any length.
	appOperationalStatelessPathRunes = 120
	// appOperationalLocalDiskWrites is the recommendation code.
	appOperationalLocalDiskWrites = "local_disk_writes"
)

// appOperationalStatelessRecommendation reports the app's recent writes under
// a state-shaped directory such as /data. Only the audit log showed them, so
// `gregale app health --explain` said nothing while the app's files vanished
// at every park (production test 2026-12-04). A failed read adds nothing: the
// summary never fails for it.
func (s *server) appOperationalStatelessRecommendation(ctx context.Context, acct state.Account, app state.App) (api.AppOperationalRecommendation, bool) {
	lister, ok := s.store.(state.CustomerEventLister)
	if !ok {
		return api.AppOperationalRecommendation{}, false
	}
	rows, err := lister.ListCustomerEvents(ctx, state.CustomerEventFilter{
		AccountID: acct.ID, KindPrefix: api.StatelessAdvisoryAuditKind, AppID: app.ID,
		Since: time.Now().UTC().Add(-appOperationalStatelessWindow), Limit: appOperationalStatelessRows,
	})
	if err != nil {
		return api.AppOperationalRecommendation{}, false
	}
	return appStatelessRecommendation(app.Slug, rows)
}

// appStatelessRecommendation names the paths the app wrote, newest first, and
// the two places the data belongs instead.
func appStatelessRecommendation(slug string, rows []state.Event) (api.AppOperationalRecommendation, bool) {
	seen := map[string]bool{}
	var paths []string
	for _, row := range rows {
		if row.Kind != api.StatelessAdvisoryAuditKind {
			continue
		}
		var batch struct {
			Events []struct {
				Path string `json:"path"`
			} `json:"events"`
		}
		if json.Unmarshal(row.Data, &batch) != nil {
			continue
		}
		for _, event := range batch.Events {
			if path := advisoryPathLabel(event.Path); path != "" && !seen[path] {
				seen[path] = true
				paths = append(paths, path)
			}
		}
	}
	if len(paths) == 0 {
		return api.AppOperationalRecommendation{}, false
	}
	written := strings.Join(paths[:min(len(paths), appOperationalStatelessPaths)], ", ")
	if more := len(paths) - appOperationalStatelessPaths; more > 0 {
		written += fmt.Sprintf(" and %d more", more)
	}
	message := "In the last 24 hours the app wrote to " + written + " on its local disk. " +
		"Gregale apps keep no data on local disk: these files are lost when the app parks or redeploys."
	next := "Keep records in managed PostgreSQL (`gregale add postgres --app " + slug + "`, Hobby plan and up) " +
		"and files in object storage (`gregale add bucket <name> --app " + slug + "`). " +
		"See each write with `gregale audit list --kind-prefix " + api.StatelessAdvisoryAuditKind + " --app " + slug + " --verbose`."
	return api.AppOperationalRecommendation{Code: appOperationalLocalDiskWrites, Severity: "warning", Message: message, Next: next}, true
}

// advisoryPathLabel makes a guest-reported path safe to print: control
// characters go, and a long name is cut.
func advisoryPathLabel(path string) string {
	path = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == utf8.RuneError {
			return -1
		}
		return r
	}, strings.TrimSpace(path))
	if utf8.RuneCountInString(path) > appOperationalStatelessPathRunes {
		path = string([]rune(path)[:appOperationalStatelessPathRunes]) + "…"
	}
	return path
}
