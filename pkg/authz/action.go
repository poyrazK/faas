// Package authz holds the organization-scoped authorization surface for
// the one-box FaaS platform. It implements the authz half of the
// auth/authz split that ADR-046 established for apid's bearer + cookie
// chain; pkg/auth/middleware answers "who is this caller?" and
// pkg/authz answers "what may they do in this org?".
//
// The seam contract referenced from pkg/state/store.go::CreateOrg's TODO
// comment — "Every org/membership/invitation accessor must be served
// through pkg/authz.RequireOrgAction(action)" — is the load-bearing
// reason this package exists. PR 4 (issue #190 / IAM-6 / ADR-061)
// ships the vocabulary + the role matrix + the LoadOrg middleware; PR
// 5+ wires every org handler through AuthorizeOrgAction.
//
// The five-role vocabulary (owner|admin|developer|viewer|billing)
// matches the SQL CHECK in migrations/00099_orgs_memberships_invitations.sql.
// The action vocabulary mirrors api.Scope* but is org-scoped, not
// api-key-scope-typed — a caller's API key scopes and their org role
// compose orthogonally.
package authz

import "github.com/onebox-faas/faas/pkg/state"

// OrgAction is one of the twelve role-checked verbs the org surface
// understands. The vocabulary is closed (issue #190 / IAM-6 / ADR-061):
// PR 5/6 add handlers that compose these constants — they do NOT add
// new ad-hoc verbs.
type OrgAction string

const (
	// OrgActionView is the read-everything baseline every role has.
	// Composed by GET /v1/orgs/{slug}, /v1/orgs/{slug}/members,
	// /v1/orgs/{slug}/invitations, etc.
	OrgActionView OrgAction = "org.view"

	// OrgActionManageMembers covers adding members directly (admin
	// path — no invitation token involved) and removing members.
	// The accept-invitation path uses OrgActionInviteMembers (the
	// inviter gates, the invitee is always implicit).
	OrgActionManageMembers OrgAction = "org.manage_members"

	// OrgActionInviteMembers is the "create an invitation token"
	// action. Distinct from ManageMembers because some customers
	// will want to allow billing-only seats to issue invites
	// without granting full member-management.
	OrgActionInviteMembers OrgAction = "org.invite_members"

	// OrgActionRemoveMembers is removing an existing member. Owner
	// only — admin cannot demote or remove (the exactly-one-owner
	// rule lives in pkg/state::RemoveOrgMember's tx; this is the
	// orthogonal role-gate check).
	OrgActionRemoveMembers OrgAction = "org.remove_members"

	// OrgActionChangeRole is PATCH /v1/orgs/{slug}/members/{user_id}.
	// Owner only — the role-change action is the one action that
	// can directly affect ownership invariants, so it stays
	// owner-only even for admins.
	OrgActionChangeRole OrgAction = "org.change_role"

	// OrgActionTransferOwnership is the vacate-the-org action.
	// Owner only; the new owner must already be a member.
	OrgActionTransferOwnership OrgAction = "org.transfer_ownership"

	// OrgActionManageBilling covers Stripe customer mapping,
	// payment-method management, and invoice reads. Billing + Owner.
	OrgActionManageBilling OrgAction = "org.manage_billing"

	// OrgActionChangePlan covers plan upgrades/downgrades. Owner
	// only — a billing seat can view invoices but cannot change
	// the plan that drives them.
	OrgActionChangePlan OrgAction = "org.change_plan"

	// OrgActionDelete is DELETE /v1/orgs/{slug} (the soft-delete
	// path — sets deleted_pending; PR 8 wires the actual purge).
	OrgActionDelete OrgAction = "org.delete"

	// OrgActionCreateApiKey is POST /v1/orgs/{slug}/keys +
	// POST /v1/orgs/{slug}/keys/{id}/rotate (mint + rotate share
	// the verb — both gate key-material issuance, the only
	// difference is whether the key replaces an old one). Owner
	// + admin. PR 6 ships this verb.
	OrgActionCreateApiKey OrgAction = "org.create_api_key"

	// OrgActionRevokeApiKey is DELETE /v1/orgs/{slug}/keys/{id}.
	// Owner + admin. PR 6 ships this verb.
	OrgActionRevokeApiKey OrgAction = "org.revoke_api_key"

	// OrgActionCreateApp gates provisioning an app in the active org.
	// Owners, admins, and developers may create; viewer and billing roles
	// cannot provision infrastructure.
	OrgActionCreateApp        OrgAction = "org.create_app"
	OrgActionReadApp          OrgAction = "org.read_app"
	OrgActionConfigureApp     OrgAction = "org.configure_app"
	OrgActionDeployApp        OrgAction = "org.deploy_app"
	OrgActionReadAppLogs      OrgAction = "org.read_app_logs"
	OrgActionManageAppSecrets OrgAction = "org.manage_app_secrets"
	// OrgActionReadAppSecretValues returns a non-production scope's sealed
	// values in plaintext for `gregale env exec` (ADR-20261128195037 §3).
	OrgActionReadAppSecretValues   OrgAction = "org.read_app_secret_values"
	OrgActionManageAppSecurity     OrgAction = "org.manage_app_security"
	OrgActionDeleteApp             OrgAction = "org.delete_app"
	OrgActionApproveAppRelease     OrgAction = "org.approve_app_release"
	ReadObjectStorage              OrgAction = "org.read_object_storage"
	ManageObjectStorage            OrgAction = "org.manage_object_storage"
	BindObjectStorage              OrgAction = "org.bind_object_storage"
	ReadObjectStorageUsage         OrgAction = "org.read_object_storage_usage"
	OrgActionReadQueues            OrgAction = "org.read_queues"
	OrgActionConfigureQueues       OrgAction = "org.configure_queues"
	OrgActionOperateQueues         OrgAction = "org.operate_queues"
	OrgActionReplayQueues          OrgAction = "org.replay_queues"
	OrgActionReadQueueUsage        OrgAction = "org.read_queue_usage"
	OrgActionReadPostgres          OrgAction = "org.read_postgres"
	OrgActionManagePostgres        OrgAction = "org.manage_postgres"
	OrgActionBindPostgres          OrgAction = "org.bind_postgres"
	OrgActionReadPostgresUsage     OrgAction = "org.read_postgres_usage"
	OrgActionReadProject           OrgAction = "org.read_project"
	OrgActionConfigureProject      OrgAction = "org.configure_project"
	OrgActionDeployProject         OrgAction = "org.deploy_project"
	OrgActionManageProjectSecurity OrgAction = "org.manage_project_security"
	OrgActionManageProjectSecrets  OrgAction = "org.manage_project_secrets" // ADR-1139
	OrgActionManageSecretGroups    OrgAction = "org.manage_secret_groups"   // ADR-20261130214124
	// ADR-20261203195815 §2–3: an organization's sandbox browser profiles.
	OrgActionReadBrowserProfiles               OrgAction = "org.read_browser_profiles"
	OrgActionManageBrowserProfiles             OrgAction = "org.manage_browser_profiles"
	OrgActionUseBrowserProfiles                OrgAction = "org.use_browser_profiles"
	OrgActionApproveProjectEnvironment         OrgAction = "org.approve_project_environment"
	OrgActionDeleteProject                     OrgAction = "org.delete_project"
	OrgActionViewApplicationStandards          OrgAction = "org.view_application_standards"
	OrgActionManageApplicationStandards        OrgAction = "org.manage_application_standards"
	OrgActionApproveApplicationStandards       OrgAction = "org.approve_application_standards"
	OrgActionSetApplicationStandardLocalIntent OrgAction = "org.set_application_standard_local_intent"
	// OrgActionManagePreviews joins or leaves a self-serve platform preview
	// for the whole organization (ADR 20261021080640). Owner + admin: it
	// changes what every member gets while acting for the company.
	OrgActionManagePreviews OrgAction = "org.manage_previews"

	// OrgActionManageSecurity changes the organization's security policy,
	// such as requiring two-factor authentication (ADR 20261114170352).
	// Owner only: it decides who may keep working in the organization.
	OrgActionManageSecurity OrgAction = "org.manage_security"

	// OrgActionManageSupportAccess grants, revokes and decides requests for
	// Gregale support access to the organization's apps
	// (ADR-20261116163508). Owner and admin.
	OrgActionManageSupportAccess OrgAction = "org.manage_support_access"

	// OrgActionViewMemberUsage reads the organization's usage costs grouped
	// by the member who created or deployed each app (ADR-20261203075738).
	// Owner, admin and billing: the roles that manage members or money.
	OrgActionViewMemberUsage OrgAction = "org.view_member_usage"
)

// AllOrgActions is the closed vocabulary in iteration order. Used by
// authorize_test.go to assert the matrix is fully populated (a missing
// cell trips the test rather than silently allow everything).
var AllOrgActions = []OrgAction{
	OrgActionView,
	OrgActionManageMembers,
	OrgActionInviteMembers,
	OrgActionRemoveMembers,
	OrgActionChangeRole,
	OrgActionTransferOwnership,
	OrgActionManageBilling,
	OrgActionChangePlan,
	OrgActionDelete,
	OrgActionCreateApiKey,
	OrgActionRevokeApiKey,
	OrgActionCreateApp,
	OrgActionReadApp,
	OrgActionConfigureApp,
	OrgActionDeployApp,
	OrgActionReadAppLogs,
	OrgActionManageAppSecrets,
	OrgActionReadAppSecretValues,
	OrgActionManageAppSecurity,
	OrgActionDeleteApp,
	OrgActionApproveAppRelease,
	ReadObjectStorage, ManageObjectStorage, BindObjectStorage, ReadObjectStorageUsage,
	OrgActionReadQueues,
	OrgActionConfigureQueues,
	OrgActionOperateQueues,
	OrgActionReplayQueues,
	OrgActionReadQueueUsage,
	OrgActionReadPostgres,
	OrgActionManagePostgres,
	OrgActionBindPostgres,
	OrgActionReadPostgresUsage,
	OrgActionReadProject,
	OrgActionConfigureProject,
	OrgActionDeployProject,
	OrgActionManageProjectSecurity,
	OrgActionManageProjectSecrets,
	OrgActionManageSecretGroups,
	OrgActionReadBrowserProfiles,
	OrgActionManageBrowserProfiles,
	OrgActionUseBrowserProfiles,
	OrgActionApproveProjectEnvironment,
	OrgActionDeleteProject,
	OrgActionViewApplicationStandards,
	OrgActionManageApplicationStandards,
	OrgActionApproveApplicationStandards,
	OrgActionSetApplicationStandardLocalIntent,
	OrgActionManagePreviews,
	OrgActionManageSecurity,
	OrgActionManageSupportAccess,
	OrgActionViewMemberUsage,
}

// AllOrgRoles is the closed role vocabulary in priority order. The
// priority is used to break ties when multiple roles would apply
// (they shouldn't — each org_memberships row has exactly one role —
// but the iteration order is load-bearing for the matrix dump tests).
var AllOrgRoles = []state.OrgRole{
	state.OrgRoleOwner,
	state.OrgRoleAdmin,
	state.OrgRoleDeveloper,
	state.OrgRoleViewer,
	state.OrgRoleBilling,
}
