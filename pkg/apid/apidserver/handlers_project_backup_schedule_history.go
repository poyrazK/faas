package apidserver

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/postgresaccess"
	"github.com/onebox-faas/faas/pkg/apid/projectaccess"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) listProjectBackupScheduleHistory(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.requireProjectBackupScheduleRead(w, r) {
		return
	}
	database, options, problem := parseProjectBackupScheduleHistory(r.URL.RawQuery)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	project, ok := s.loadProject(w, r, acct)
	if !ok {
		return
	}
	reader, ok := s.store.(state.ProjectBackupScheduleHistoryReader)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("The backup schedule history catalog is unavailable."))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	ctx, err := postgresaccess.PersonalContext(ctx, s.store, acct.ID)
	organization := managedpostgres.Organization(ctx)
	if err != nil || organization == "" {
		api.WriteProblem(w, api.ErrCapacity("The project PostgreSQL ownership could not be established."))
		return
	}
	scope := backupBatchDigest([]string{"backup-schedule-history-v1", actorAccount(r, acct).ID, acct.ID, organization, project.ID, database})
	after, problem := decodeBackupScheduleCursor(scope, options.Cursor)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	items, err := reader.ListProjectBackupScheduleHistory(ctx, state.ProjectBackupScheduleHistoryQuery{
		OwnerID: acct.ID, OrganizationID: organization, ProjectID: project.ID,
		Database: database, AfterDigest: after, Limit: options.Limit + 1,
	})
	if err != nil {
		writeBackupScheduleChangeError(w, err)
		return
	}

	page := api.ProjectBackupScheduleHistoryPage{Project: project.Slug, ProjectID: project.ID, Items: items, CoverageComplete: true}
	if len(items) > options.Limit {
		page.Items = items[:options.Limit]
		page.NextCursor, err = encodeBackupScheduleCursor(scope, page.Items[len(page.Items)-1].PlanID)
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("The backup schedule history cursor could not be created."))
			return
		}
	}
	grant, _ := projectaccess.From(ctx)
	for i := range page.Items {
		page.Items[i].FirstRun = page.Items[i].FirstRunCheck(project.Slug, grant.Org.Slug)
	}
	writeJSON(w, http.StatusOK, page)
}

func parseProjectBackupScheduleHistory(rawQuery string) (string, api.ProjectBackupSchedulePageOptions, *api.Problem) {
	query, err := url.ParseQuery(rawQuery)
	database := query.Get("database")
	if err != nil || len(query["database"]) != 1 ||
		!isBackupScheduleDatabaseID(database) && !api.ValidManagedPostgresDatabaseName(database) {
		return "", api.ProjectBackupSchedulePageOptions{}, api.ErrValidation("a database name or canonical UUID is required")
	}
	delete(query, "database")
	options, problem := parseBackupSchedulePagination(query)
	return database, options, problem
}

func parseBackupSchedulePagination(query url.Values) (api.ProjectBackupSchedulePageOptions, *api.Problem) {
	options := api.ProjectBackupSchedulePageOptions{Limit: api.ProjectBackupScheduleHistoryDefaultLimit}
	for key, values := range query {
		if len(values) != 1 {
			return options, api.ErrValidation("backup schedule pagination accepts one value per parameter")
		}
		switch key {
		case "limit":
			limit, err := strconv.Atoi(values[0])
			if err != nil || limit < 1 || limit > api.ProjectBackupScheduleHistoryMaxLimit {
				return options, api.ErrValidation("backup schedule limit must be between 1 and 20")
			}
			options.Limit = limit
		case "cursor":
			options.Cursor = values[0]
			if options.Cursor == "" || len(options.Cursor) > api.ProjectBackupScheduleHistoryMaxCursor {
				return options, api.ErrValidation("invalid backup schedule cursor")
			}
		default:
			return options, api.ErrValidation("unknown backup schedule parameter")
		}
	}
	return options, nil
}

func encodeBackupScheduleCursor(scope, planID string) (string, error) {
	anchor, err := uuid.Parse(planID)
	if err != nil {
		return "", err
	}
	// A candidate may be filtered out, so the cursor carries a digest of the plan ID.
	digest := sha256.Sum256(anchor[:])
	return base64.RawURLEncoding.EncodeToString([]byte(scope + ":" + hex.EncodeToString(digest[:]))), nil
}

func decodeBackupScheduleCursor(scope, cursor string) ([]byte, *api.Problem) {
	if cursor == "" {
		return nil, nil
	}
	text, err := base64.RawURLEncoding.Strict().DecodeString(cursor)
	cursorScope, anchor, found := strings.Cut(string(text), ":")
	digest, hexErr := hex.DecodeString(anchor)
	if err != nil || !found || cursorScope != scope || hexErr != nil || len(digest) != sha256.Size {
		return nil, api.ErrValidation("invalid backup schedule cursor for this scope")
	}
	return digest, nil
}
