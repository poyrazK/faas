package apidserver

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

// The browser ticket carries the GitHub identity and reviewed head, scoped to
// one private parent and one secret name and scope.
type firstGitPreviewSecretSource struct {
	Production    bool `json:",omitempty"`
	Repo          string
	RepoID        int64
	Install       int64
	PR            int
	Base          string
	Commit        string
	Root          string
	ReviewExpires time.Time `json:"-"`
}

func (s *server) offerFirstGitPreviewSecretEntry(w http.ResponseWriter, r *http.Request, acct state.Account, p firstGitPreviewPlan) {
	key := p.Receipt.MissingKeys[0]
	request := r.Clone(r.Context())
	// The operation and next key are server-validated. Retrying while
	// blocked returns the same one-time page across management clients.
	namespace := "first-git-preview-secret-"
	if p.production {
		namespace = "first-git-production-secret-"
	}
	request.Header.Set("Idempotency-Key", namespace+p.AttemptID+"-"+key)
	start := s.idempotentWithInEnvironment("", func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		s.mintFirstGitPreviewSecretEntry(w, r, acct, p, key)
	}, s.firstGitPreviewSecretEntryUsed, false)
	s.requireScope(api.ScopesSecretRequestSurface...)(start)(w, request, acct)
}

// If the owner deliberately removed a value after using its entry page,
// the still-current operation can issue another page for that missing key.
func (s *server) firstGitPreviewSecretEntryUsed(ctx context.Context, acct state.Account, status int, body []byte) bool {
	if status != http.StatusOK {
		return false
	}
	var receipt struct {
		SecretEntry *api.FirstGitPreviewSecretEntry `json:"secret_entry"`
	}
	if json.Unmarshal(body, &receipt) != nil || receipt.SecretEntry == nil {
		return true
	}
	link, err := url.Parse(receipt.SecretEntry.EntryURL)
	if err != nil {
		return true
	}
	ticket, err := s.openSecretEntryTicket(link.Query().Get("secret"))
	if err != nil || ticket.AccountID != acct.ID || ticket.FirstGitPreview == nil {
		return true
	}
	hash, err := hex.DecodeString(ticket.ExchangeHash)
	if err != nil {
		return true
	}
	_, claimed, err := s.store.PeekCliAuthCode(ctx, hash)
	return errors.Is(err, state.ErrNotFound) || err == nil && claimed != ""
}

func (s *server) mintFirstGitPreviewSecretEntry(w http.ResponseWriter, r *http.Request, acct state.Account, p firstGitPreviewPlan, key string) {
	var parent state.App
	if p.production {
		var err error
		parent, err = s.store.AppByID(r.Context(), p.parentID().String())
		if err != nil || !p.matchesProductionApp(parent) {
			api.WriteProblem(w, api.ErrSourceRefStale("the reviewed production secret target changed"))
			return
		}
	} else {
		var problem *api.Problem
		parent, problem = s.firstGitPreviewParent(r, acct, p)
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
	}
	actor := actorAccount(r, acct)
	owner, problem := appaccess.AuthorizeRoute(r, s.store, loadOrgAuditFrom(s.audit), actor, parent, secretEntryRoute)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	_, credential, _, _ := middleware.PrincipalFrom(r)
	source := &firstGitPreviewSecretSource{Production: p.production, Repo: p.Repo, RepoID: p.RepoID, Install: p.InstallID,
		PR: p.PR, Base: p.Base, Commit: p.Receipt.CommitSHA, Root: p.Receipt.SourceRoot, ReviewExpires: *p.Receipt.ReviewExpires}
	ref := p.Base
	if p.PR > 0 {
		ref = fmt.Sprintf("PR %d", p.PR)
	}
	input := api.SecretEntryRequest{Key: key, Scope: api.PreviewEnvScope,
		Reason: fmt.Sprintf("Set a test secret for %s %s at commit %.12s.", p.Repo, ref, p.Receipt.CommitSHA)}
	if p.production {
		source.ReviewExpires = source.ReviewExpires.Add(api.FirstGitPreviewReceiptTTL)
		input.Scope = api.DefaultEnvScope
		input.Reason = fmt.Sprintf("Set a production secret for the staged release of %s at commit %.12s.", p.Repo, p.Receipt.CommitSHA)
	}
	page, err := s.mintSecretEntry(r.Context(), owner, actor, credential, parent, input.Scope, input, secretEntryTarget{preview: source})
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not start scoped secret entry"))
		return
	}
	s.audit.Emit(r.Context(), "secret.entry_requested", &acct.ID, map[string]any{"app_id": parent.ID, "name": key, "scope": input.Scope})
	p.Receipt.SecretEntry = &api.FirstGitPreviewSecretEntry{Key: key, Scope: input.Scope, EntryURL: page.EntryURL, ExpiresAt: page.ExpiresAt}
	writeFirstGitReceipt(w, p.Receipt)
}

func (s *server) firstGitPreviewSecretTarget(r *http.Request, app state.App, ticket secretEntryTicket) bool {
	source := ticket.FirstGitPreview
	if source == nil {
		return true
	}
	p := firstGitPreviewPlan{AccountID: ticket.AccountID, Repo: source.Repo, RepoID: source.RepoID,
		InstallID: source.Install, PR: source.PR, Base: source.Base,
		Receipt: api.FirstGitPreview{App: ticket.App, CommitSHA: source.Commit, SourceRoot: source.Root}}
	scope := api.PreviewEnvScope
	if source.Production {
		scope = api.DefaultEnvScope
	}
	visible := app.Visibility == api.AppVisibilityInternal || !source.Production && app.Visibility == api.AppVisibilityPublic
	if ticket.Scope != scope || app.ProjectID != "" || app.PreviewOfSlug != "" || app.RootDir != source.Root ||
		app.AccountID != p.AccountID || app.ID != p.parentID().String() || app.Status != state.AppActive || !visible {
		return false
	}
	// A value supplied elsewhere can already unblock the run. An earlier
	// entry link must stay limited to a missing value in its approved scope.
	if source.Production {
		acct, err := s.store.AccountByID(r.Context(), ticket.AccountID)
		if err != nil || !p.matchesProductionApp(app) {
			return false
		}
		if _, problem := s.firstGitProductionBaseline(r.Context(), acct, app); problem != nil {
			return false
		}
	}
	_, err := s.store.GetAppSecretInScope(r.Context(), ticket.AccountID, app.ID, ticket.Scope, ticket.Key)
	return errors.Is(err, state.ErrNotFound) && s.checkFirstGitPreviewHead(r.Context(), p) == nil
}
