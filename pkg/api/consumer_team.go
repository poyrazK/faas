package api

import "time"

// Consumer teams (ADR-20261209184216): one consumer, one subscription, with
// an owner, admins and members who share the plan's usage pool.

// Consumer team problem codes.
const (
	CodeConsumerTeamMemberCap = "consumer_team_member_cap"
	// CodeConsumerMemberLimitExceeded is a team member past their own
	// monthly unit cap; the rest of the team keeps working.
	CodeConsumerMemberLimitExceeded   = "consumer_member_limit_exceeded"
	CodeConsumerTeamOverMemberCap     = "consumer_team_over_member_cap"
	CodeConsumerTeamInviteRateLimited = "consumer_team_invite_rate_limited"
	CodeConsumerTeamForbidden         = "consumer_team_forbidden"
	CodeConsumerTeamUnavailable       = "consumer_team_unavailable"
	CodeConsumerTeamRateLimited       = "consumer_team_rate_limited"
	CodeConsumerTeamInviteInvalid     = "consumer_team_invite_invalid"
	CodeConsumerTeamsNotReleased      = "consumer_teams_not_released"
)

// Consumer team roles.
const (
	ConsumerTeamRoleOwner  = "owner"
	ConsumerTeamRoleAdmin  = "admin"
	ConsumerTeamRoleMember = "member"
)

// ConsumerTeamLinkTTL is how long a hosted team page link opens the page.
const ConsumerTeamLinkTTL = time.Hour

// ConsumerTeamMember is one member as the team sees it.
type ConsumerTeamMember struct {
	ID     string `json:"id"`
	Role   string `json:"role"`
	Status string `json:"status"`
	Email  string `json:"email,omitempty"`
	// MonthlyUnitCap is the member's own cap inside the shared pool; 0 is
	// none.
	MonthlyUnitCap  int64      `json:"monthly_unit_cap"`
	InviteExpiresAt *time.Time `json:"invite_expires_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	JoinedAt        *time.Time `json:"joined_at,omitempty"`
	RemovedAt       *time.Time `json:"removed_at,omitempty"`
}

// ConsumerTeamResponse is the team: its members (removed ones only when
// asked), the plan's seats, the caller's own member and, for owner and
// admins, the hosted page link.
type ConsumerTeamResponse struct {
	Members   []ConsumerTeamMember `json:"members"`
	Seats     int                  `json:"seats"`
	SeatsUsed int                  `json:"seats_used"`
	You       string               `json:"you"`
	YourRole  string               `json:"your_role"`
	PageURL   string               `json:"page_url,omitempty"`
}

// InviteConsumerTeamMemberRequest invites one address as admin or member.
type InviteConsumerTeamMemberRequest struct {
	Email string `json:"email"`
	Role  string `json:"role,omitempty"`
}

// InviteConsumerTeamMemberResponse is the new invite and its join URL, which
// is shown only here: the token is stored hashed.
type InviteConsumerTeamMemberResponse struct {
	Member  ConsumerTeamMember `json:"member"`
	JoinURL string             `json:"join_url"`
	Emailed bool               `json:"emailed"`
}

// UpdateConsumerTeamMemberRequest changes a member below owner. Omitted
// fields stay.
type UpdateConsumerTeamMemberRequest struct {
	Role           *string `json:"role,omitempty"`
	MonthlyUnitCap *int64  `json:"monthly_unit_cap,omitempty"`
}

// RemoveConsumerTeamMemberResponse is the removed member and how many of
// their keys were revoked with them.
type RemoveConsumerTeamMemberResponse struct {
	Member      ConsumerTeamMember `json:"member"`
	KeysRevoked int                `json:"keys_revoked"`
}

// TransferConsumerTeamRequest hands ownership to an active member; the old
// owner becomes an admin.
type TransferConsumerTeamRequest struct {
	MemberID string `json:"member_id"`
}

// ConsumerTeamUsageMember is one member's share of the pool over the
// window.
type ConsumerTeamUsageMember struct {
	MemberID      string `json:"member_id"`
	Email         string `json:"email,omitempty"`
	Role          string `json:"role"`
	Requests      int64  `json:"requests"`
	Errors        int64  `json:"errors"`
	BillableUnits int64  `json:"billable_units"`
}

// ConsumerTeamUsageResponse sums member usage over whole UTC months, the
// current one included.
type ConsumerTeamUsageResponse struct {
	From    time.Time                 `json:"from"`
	To      time.Time                 `json:"to"`
	Members []ConsumerTeamUsageMember `json:"members"`
}

// ConsumerTeamUsageMonthsMax bounds ?months= on the team usage read.
const ConsumerTeamUsageMonthsMax = 12

// JoinConsumerTeamRequest accepts an invite with its token.
type JoinConsumerTeamRequest struct {
	Token string `json:"token"`
}

// JoinConsumerTeamResponse is the new member and, on key apps, their first
// key, shown once.
type JoinConsumerTeamResponse struct {
	Member ConsumerTeamMember `json:"member"`
	Key    string             `json:"key,omitempty"`
	KeyID  string             `json:"key_id,omitempty"`
	// OAuth is true when the app signs consumers in with OAuth: no key is
	// issued, and the invitee connects the server in their MCP client.
	OAuth bool `json:"oauth,omitempty"`
}

// ValidConsumerTeamInviteRole reports whether role may be given by invite or
// role change.
func ValidConsumerTeamInviteRole(role string) bool {
	return role == ConsumerTeamRoleAdmin || role == ConsumerTeamRoleMember
}

// Webhook events about consumer teams (ADR-20261209184216 §6).
const (
	WebhookEventConsumerMemberJoined  = "consumer.member_joined"
	WebhookEventConsumerMemberRemoved = "consumer.member_removed"
)

// APIConsumerMemberWebhookPayload is delivered with consumer.member_joined
// when a person accepts a team invite (by key or by OAuth sign-in) and with
// consumer.member_removed when an owner or admin removes a member.
type APIConsumerMemberWebhookPayload struct {
	AppID       string    `json:"app_id"`
	ConsumerID  string    `json:"consumer_id"`
	ExternalRef string    `json:"external_ref"`
	MemberID    string    `json:"member_id"`
	Email       string    `json:"email"`
	Role        string    `json:"role"`
	OccurredAt  time.Time `json:"occurred_at"`
}
