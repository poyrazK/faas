package apidgrpc

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	apidpb "github.com/onebox-faas/faas/api/proto/onebox/faas/apid/v1"
)

// OAuth consumer enrollment refusals (ADR-20261124094745).
var (
	// ErrOAuthConsumersOff: the app does not enroll OAuth callers.
	ErrOAuthConsumersOff = errors.New("apidgrpc: OAuth consumers are off for the app")
	// ErrOAuthConsumerSignupLimit: the app took its sign-ups for the day.
	ErrOAuthConsumerSignupLimit = errors.New("apidgrpc: the app took its sign-ups for the day")
	// ErrOAuthConsumerRefused: apid will not enroll this caller on this app
	// however often it is asked (the free plan is gone, or the identity is
	// invalid).
	ErrOAuthConsumerRefused = errors.New("apidgrpc: the app cannot enroll this caller")
	// ErrOAuthLinkKeyRejected: the key is not a live key of the app's
	// consumers.
	ErrOAuthLinkKeyRejected = errors.New("apidgrpc: the key is not a live key of the app's consumers")
	// ErrOAuthLinkConflict: the identity is linked to another key's
	// consumer; the app owner unlinks it first.
	ErrOAuthLinkConflict = errors.New("apidgrpc: the identity is linked to another consumer")
	// ErrOAuthLinkInvalidIdentity: the caller's issuer or subject cannot be
	// an identity (too long, not UTF-8).
	ErrOAuthLinkInvalidIdentity = errors.New("apidgrpc: the caller's identity is invalid")
)

// OAuthEmail is a verified token's email claim and whether its issuer
// vouched for it (email_verified). Only a verified address gets consumer
// email (ADR-20261209184217 §5).
type OAuthEmail struct {
	Address  string
	Verified bool
}

// LinkOAuthConsumer points a verified OAuth caller at the consumer whose
// key it proved and returns that consumer's ID. ErrOAuthConsumersOff (also
// for an apid older than the RPC), ErrOAuthLinkKeyRejected and
// ErrOAuthLinkConflict are refusals; any other error means apid could not
// answer.
func (c OAuthConsumers) LinkOAuthConsumer(ctx context.Context, accountID, appID, issuer, subject string, email OAuthEmail, key string) (string, error) {
	resp, err := c.Auth.cli.LinkOAuthConsumer(ctx, &apidpb.LinkOAuthConsumerRequest{
		AccountId: accountID, AppId: appID, Issuer: issuer, Subject: subject, Email: email.Address, EmailVerified: email.Verified, Key: key})
	switch status.Code(err) {
	case codes.OK:
		return resp.GetConsumerId(), nil
	case codes.FailedPrecondition, codes.Unimplemented, codes.NotFound:
		return "", ErrOAuthConsumersOff
	case codes.PermissionDenied:
		return "", ErrOAuthLinkKeyRejected
	case codes.InvalidArgument:
		return "", ErrOAuthLinkInvalidIdentity
	case codes.AlreadyExists:
		return "", ErrOAuthLinkConflict
	}
	return "", fmt.Errorf("apidgrpc: LinkOAuthConsumer: %w", err)
}

// UpgradeLink returns the consumer's upgrade page link and when it
// expires, or "" when the app offers no upgrade (or apid predates the
// RPC). Any error means apid could not answer.
func (c OAuthConsumers) UpgradeLink(ctx context.Context, accountID, appID, consumerID string) (string, time.Time, error) {
	resp, err := c.Auth.cli.ConsumerUpgradeLink(ctx, &apidpb.ConsumerUpgradeLinkRequest{AccountId: accountID, AppId: appID, ConsumerId: consumerID})
	switch status.Code(err) {
	case codes.OK:
		return resp.GetUrl(), time.UnixMilli(resp.GetExpiresAtUnixMs()), nil
	case codes.Unimplemented, codes.NotFound:
		return "", time.Time{}, nil
	}
	return "", time.Time{}, fmt.Errorf("apidgrpc: ConsumerUpgradeLink: %w", err)
}

// CredentialsLink returns the consumer's credentials page link and when it
// expires, or "" when the app declares no credentials (or apid predates the
// RPC). Any error means apid could not answer (ADR-20261206150000).
func (c OAuthConsumers) CredentialsLink(ctx context.Context, accountID, appID, consumerID string) (string, time.Time, error) {
	resp, err := c.Auth.cli.ConsumerCredentialsLink(ctx, &apidpb.ConsumerUpgradeLinkRequest{AccountId: accountID, AppId: appID, ConsumerId: consumerID})
	switch status.Code(err) {
	case codes.OK:
		return resp.GetUrl(), time.UnixMilli(resp.GetExpiresAtUnixMs()), nil
	case codes.Unimplemented, codes.NotFound:
		return "", time.Time{}, nil
	}
	return "", time.Time{}, fmt.Errorf("apidgrpc: ConsumerCredentialsLink: %w", err)
}

// OAuthConsumers is how a gateway turns a verified OAuth caller of an MCP
// server into the app's API consumer: it asks apid, the only writer of
// consumers.
type OAuthConsumers struct {
	Auth *AuthClientImpl
}

// OAuthConsumer is the consumer an OAuth caller is enrolled as.
type OAuthConsumer struct {
	ID string
	// Active is false for a revoked or closed consumer.
	Active bool
	// AccountTools is the app's opt-in to MCP account tools
	// (ADR-20261125194510); an older apid never sets it.
	AccountTools bool
	// MemberID is the caller's team member (ADR-20261209184216 §3); an
	// older apid never sets it.
	MemberID string
}

// EnrollOAuthConsumer returns the consumer issuer and subject are on the
// app. ErrOAuthConsumersOff and ErrOAuthConsumerSignupLimit are refusals;
// any other error means apid could not answer.
func (c OAuthConsumers) EnrollOAuthConsumer(ctx context.Context, accountID, appID, issuer, subject string, email OAuthEmail) (OAuthConsumer, error) {
	resp, err := c.Auth.cli.EnrollOAuthConsumer(ctx, &apidpb.EnrollOAuthConsumerRequest{
		AccountId: accountID, AppId: appID, Issuer: issuer, Subject: subject, Email: email.Address,
		EmailVerified: email.Verified})
	switch status.Code(err) {
	case codes.OK:
		return OAuthConsumer{ID: resp.GetConsumerId(), Active: resp.GetActive(), AccountTools: resp.GetAccountTools(),
			MemberID: resp.GetMemberId()}, nil
	case codes.FailedPrecondition, codes.Unimplemented:
		// An apid older than the RPC enrolls nobody (ADR-20261124094745).
		return OAuthConsumer{}, ErrOAuthConsumersOff
	case codes.ResourceExhausted:
		return OAuthConsumer{}, ErrOAuthConsumerSignupLimit
	case codes.NotFound, codes.InvalidArgument:
		return OAuthConsumer{}, ErrOAuthConsumerRefused
	}
	return OAuthConsumer{}, fmt.Errorf("apidgrpc: EnrollOAuthConsumer: %w", err)
}

// ErrAccountToolsOff: apid will not answer the app's account tools for
// this consumer (the opt-in is off, the consumer is gone, or apid predates
// the RPC).
var ErrAccountToolsOff = errors.New("apidgrpc: account tools are off for the app")

// AccountTool returns an MCP account tool's JSON answer for a consumer
// (ADR-20261125194510). ErrAccountToolsOff is a refusal; any other error
// means apid could not answer.
func (c OAuthConsumers) AccountTool(ctx context.Context, accountID, appID, consumerID, tool string) ([]byte, error) {
	resp, err := c.Auth.cli.ConsumerAccountTool(ctx, &apidpb.ConsumerAccountToolRequest{
		AccountId: accountID, AppId: appID, ConsumerId: consumerID, Tool: tool})
	switch status.Code(err) {
	case codes.OK:
		return resp.GetResultJson(), nil
	case codes.FailedPrecondition, codes.Unimplemented, codes.NotFound, codes.InvalidArgument:
		return nil, ErrAccountToolsOff
	}
	return nil, fmt.Errorf("apidgrpc: ConsumerAccountTool: %w", err)
}

// TenantUpgradeLinks asks apid for platform tenants' plan page links
// (ADR-20261219084814 §5).
type TenantUpgradeLinks struct {
	Auth *AuthClientImpl
}

// TenantUpgradeLink returns the tenant's plan page link and when it
// expires, or "" when it has no bigger plan (or apid predates the RPC).
// Any error means apid could not answer.
func (c TenantUpgradeLinks) TenantUpgradeLink(ctx context.Context, accountID, tenantID string) (string, time.Time, error) {
	return c.TenantFeatureUpgradeLink(ctx, accountID, tenantID, nil)
}

// TenantFeatureUpgradeLink is TenantUpgradeLink for a bigger plan that
// includes features (ADR-20261221215854 §5). It is "" when apid did not
// check them: an older apid would link to a plan that may not help.
func (c TenantUpgradeLinks) TenantFeatureUpgradeLink(ctx context.Context, accountID, tenantID string, features []string) (string, time.Time, error) {
	resp, err := c.Auth.cli.PlatformTenantUpgradeLink(ctx, &apidpb.PlatformTenantUpgradeLinkRequest{AccountId: accountID, TenantId: tenantID, Features: features})
	switch status.Code(err) {
	case codes.OK:
		if !slices.Equal(resp.GetCheckedFeatures(), features) {
			return "", time.Time{}, nil
		}
		return resp.GetUrl(), time.UnixMilli(resp.GetExpiresAtUnixMs()), nil
	case codes.Unimplemented, codes.NotFound:
		return "", time.Time{}, nil
	}
	return "", time.Time{}, fmt.Errorf("apidgrpc: PlatformTenantUpgradeLink: %w", err)
}
