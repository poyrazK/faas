package orgmoves

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// ConvertStore is what converting an organization to a personal account
// reads and writes.
type ConvertStore interface {
	Store
	state.OrgConvertStore
}

const convertDocsURL = "https://gregale.dev/docs/account#converting-an-organization-to-a-personal-account"

// Conversion is a conversion's answer and the keys it revoked, whose
// creators the caller mails.
type Conversion struct {
	Response    api.OrgConvertResponse
	RevokedKeys []state.OrgConvertedKey
}

// Convert moves every project and standalone app of org into actor's
// personal account in one transaction (ADR-20261204061753). The route has
// already checked that actor is an owner of org and that org is shared.
func Convert(ctx context.Context, store ConvertStore, actor state.Account, org state.Org, dryRun bool) (Conversion, *api.Problem) {
	personal, err := store.OrgByPersonalAccount(ctx, actor.ID)
	if err != nil {
		return Conversion{}, api.ErrInternal("Gregale could not read your personal account.").
			WithHint("Try again in a moment; if it keeps failing, contact support.")
	}
	limits, _ := api.LimitsFor(actor.Plan)
	out, err := store.ConvertOrgToPersonal(ctx, state.OrgConvertRequest{
		OrgID: org.ID, PersonalOrgID: personal.ID, ActorAccountID: actor.ID,
		PersonalLimits: limits, DatabaseFit: databaseFit, DryRun: dryRun,
	})
	if err != nil {
		return Conversion{}, ConvertProblem(err, org, actor.Plan)
	}
	resp := api.OrgConvertResponse{
		Org: org.Slug, PersonalOrg: personal.Slug, Moves: make([]api.OrgMoveResponse, 0, len(out.Moves)),
		RevokedKeys: len(out.RevokedKeys), DryRun: out.DryRun,
	}
	for _, m := range out.Moves {
		resp.Moves = append(resp.Moves, api.OrgMoveResponse{
			ID: m.ID, Kind: string(m.Kind), Name: m.SubjectName, FromOrg: org.Slug, ToOrg: personal.Slug,
			AppIDs: m.AppIDs, DatabaseIDs: m.DatabaseIDs, CreatedAt: m.CreatedAt,
			Apps: m.AppSlugs, Databases: m.DatabaseNames, DryRun: m.DryRun,
		})
	}
	return Conversion{Response: resp, RevokedKeys: out.RevokedKeys}, nil
}

var convertBlockerLabels = map[string]string{
	state.OrgConvertBlockerNamespace: "created by another account (a personal account holds only its own):",
	state.OrgConvertBlockerDatabase:  "managed PostgreSQL database bound to no app:",
	state.OrgConvertBlockerBucket:    "object bucket bound to no app:",
}

// ConvertProblem answers a refused conversion.
func ConvertProblem(err error, org state.Org, plan api.Plan) *api.Problem {
	var blocked *state.OrgResourceMoveBlockedError
	var moveErr *state.OrgConvertMoveError
	switch {
	case errors.Is(err, state.ErrOrgConvertOtherMembers):
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Organization has other members",
			fmt.Sprintf("%s has members besides you; only an organization with one member converts to a personal account.", org.Slug)).
			WithHint("Remove the other members first, or transfer the organization to one of them.").WithDocs(convertDocsURL)
	// The moves return these wrapped in an OrgConvertMoveError; answer them
	// for the whole conversion, not for the one move.
	case errors.Is(err, state.ErrOrgResourceMoveSourceUnavailable):
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Organization cannot give up apps",
			fmt.Sprintf("%s is suspended, past due or being deleted, so nothing moves out of it.", org.Slug)).
			WithHint("Settle the organization's billing or account hold first.").WithDocs(convertDocsURL)
	case errors.Is(err, state.ErrOrgResourceMoveChanged):
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Changed during the conversion",
			"An app or database was added or removed while the organization was converting; nothing was converted.").
			WithHint("Convert again; the conversion checks what is there now.")
	case errors.As(err, &moveErr):
		// One project or app did not fit or was blocked: answer as its move
		// would, naming it, with the personal account as the target.
		problem := Problem(moveErr.Err, string(moveErr.Kind), moveErr.Name, state.Org{Slug: "your personal account", Personal: true}, plan)
		problem.Detail = "Nothing was converted. " + problem.Detail
		return problem
	case errors.As(err, &blocked):
		items := make([]string, 0, len(blocked.Blockers))
		for _, b := range blocked.Blockers {
			label := convertBlockerLabels[b.Kind]
			if label == "" {
				label = blockerLabels[b.Kind]
			}
			items = append(items, strings.TrimSpace(label+" "+b.Name))
		}
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Conversion blocked",
			fmt.Sprintf("%s cannot become part of your personal account yet: %s.", org.Slug, strings.Join(items, "; "))).
			WithHint("Delete each one, move it to another organization, or bind it to an app, then convert again.").
			WithDocs(convertDocsURL)
	}
	return api.ErrInternal("Gregale could not convert the organization.").
		WithHint("Try again in a moment; if it keeps failing, contact support.")
}
