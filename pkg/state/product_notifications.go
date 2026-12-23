package state

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/productcontrol"
)

type ProductNotificationScope struct{ ProductPlanScope }

type ProductNotificationStore interface {
	GetProductNotification(context.Context, ProductNotificationScope, string) (api.ProductNotification, error)
	ListProductNotifications(context.Context, ProductNotificationScope, string, string) (api.ProductNotificationPage, error)
	UpdateProductNotification(context.Context, ProductNotificationScope, api.ProductNotificationUpdate) (api.ProductNotification, error)
}

type productNotificationSource struct {
	value   api.ProductNotification
	version string
}

type productNotificationRead struct {
	sourceVersion string
	read          bool
	version       int64
	expires       time.Time
}

type productNotificationCursor struct {
	Scope string    `json:"scope"`
	ID    string    `json:"id"`
	At    time.Time `json:"at"`
}

func notificationCursor(s ProductNotificationScope, filter, raw string) (productNotificationCursor, error) {
	c := productNotificationCursor{Scope: productOwnerHash([]string{"notification/v1", s.AccountID, s.AppID, s.TenantID, s.AuthAppID, s.OrganizationID, filter})}
	if filter != "all" && filter != "unread" {
		return c, ErrInvalidArgument
	}
	if raw == "" {
		return c, nil
	}
	if len(raw) > api.ProductControlOwnerCursorMaxBytes {
		return c, ErrInvalidArgument
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(raw)
	if err != nil {
		return c, ErrInvalidArgument
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	var out productNotificationCursor
	if d.Decode(&out) != nil || d.Decode(new(any)) != io.EOF || out.Scope != c.Scope || out.At.IsZero() {
		return c, ErrInvalidArgument
	}
	if _, _, ok := productcontrol.NotificationReference(out.ID); !ok {
		return c, ErrInvalidArgument
	}
	return out, nil
}

func notificationPage(s ProductNotificationScope, now time.Time) api.ProductNotificationPage {
	return api.ProductNotificationPage{AccountID: s.AccountID, AppID: s.AppID, TenantID: s.TenantID, Items: []api.ProductNotification{}, ObservedAt: now, WindowStart: now.Add(-api.ProductControlNotificationWindow), ReadStateScope: "workspace"}
}

func notificationSource(kind, id, feature, helpKind, version string, at time.Time) productNotificationSource {
	source := "work"
	if helpKind != "" {
		source = "help"
	}
	return productNotificationSource{value: api.ProductNotification{ID: source + "/" + id, ReferenceID: id, Kind: kind, Feature: feature, HelpKind: helpKind, OccurredAt: at.UTC().Truncate(time.Microsecond)}, version: version}
}

// notificationTrialSource projects a customer's trial for members who can
// manage billing (ADR-20261022180921 amendment 1): a reminder from 3 days and
// again from 1 day before a trial that requires a payment method ends, then
// its outcome once resolved. Each phase is a new source version, so it is
// unread again and emailed once. Postgres computes the same phases in
// ProductNotificationList.
func notificationTrialSource(tenantID string, startsAt, endsAt time.Time, resolvedAt *time.Time, outcome string, requiresPaymentMethod bool, now time.Time) (productNotificationSource, bool) {
	micros := func(t time.Time) string { return strconv.FormatInt(t.UnixMicro(), 10) }
	source := func(kind, version string, at time.Time) productNotificationSource {
		return productNotificationSource{value: api.ProductNotification{ID: "trial/" + tenantID, ReferenceID: tenantID, Kind: kind, OccurredAt: at.UTC().Truncate(time.Microsecond)}, version: version}
	}
	if resolvedAt != nil {
		if outcome != ProductTrialConverted && outcome != ProductTrialFellBack {
			return productNotificationSource{}, false
		}
		return source("trial_"+outcome, "trial:"+outcome+":"+micros(*resolvedAt), *resolvedAt), true
	}
	if !requiresPaymentMethod {
		return productNotificationSource{}, false
	}
	for _, phase := range []struct {
		kind, name string
		before     time.Duration
	}{{api.ProductTrialEndsTomorrow, "1d", api.ProductControlTrialFinalReminder}, {api.ProductTrialEndsSoon, "3d", api.ProductControlTrialFirstReminder}} {
		if at := endsAt.Add(-phase.before); !now.Before(at) {
			if at.Before(startsAt) {
				at = startsAt
			}
			return source(phase.kind, "trial:"+phase.name+":"+micros(endsAt), at), true
		}
	}
	return productNotificationSource{}, false
}

// notificationKeySource reminds a workspace that a live key with no
// replacement expires: from 7 days and from 1 day before (ADR-20261216185411;
// the key branch of ProductNotificationList is the Postgres twin).
func notificationKeySource(key api.ProductCustomerKey, replaced bool, now time.Time) (productNotificationSource, bool) {
	if replaced || key.StateAt(now) != api.ProductCustomerKeyActive {
		return productNotificationSource{}, false
	}
	for _, phase := range []struct {
		kind, name string
		before     time.Duration
	}{{api.ProductKeyExpiresTomorrow, "1d", api.ProductControlKeyFinalReminder}, {api.ProductKeyExpiresSoon, "7d", api.ProductControlKeyFirstReminder}} {
		if at := key.ExpiresAt.Add(-phase.before); !now.Before(at) {
			if at.Before(key.CreatedAt) {
				at = key.CreatedAt
			}
			return productNotificationSource{value: api.ProductNotification{ID: "key/" + key.ID, ReferenceID: key.ID, Kind: phase.kind, OccurredAt: at.UTC().Truncate(time.Microsecond)},
				version: "key:" + phase.name + ":" + strconv.FormatInt(key.ExpiresAt.UnixMicro(), 10)}, true
		}
	}
	return productNotificationSource{}, false
}

func notificationWorkVersion(state string, at time.Time) string {
	return "work:" + state + ":" + strconv.FormatInt(at.UnixMicro(), 10)
}

func notificationProjection(s ProductNotificationScope, source productNotificationSource, read productNotificationRead, now time.Time) api.ProductNotification {
	n := source.value
	n.Revision = productOwnerHash([]string{"notification/v1", s.AccountID, s.AppID, s.TenantID, s.AuthAppID, s.OrganizationID, n.ID, source.version})
	if read.expires.After(now) {
		n.ReadVersion = read.version
		n.Read = read.read && read.sourceVersion == source.version
	}
	return n
}

func notificationUpdate(current api.ProductNotification, req api.ProductNotificationUpdate) (api.ProductNotification, bool, error) {
	if req.Revision != current.Revision {
		return current, false, ErrConflict
	}
	if current.Read == *req.Read {
		return current, false, nil
	}
	if current.ReadVersion != *req.ExpectedVersion || current.ReadVersion >= api.ProductControlNotificationMaxUpdates {
		return current, false, ErrConflict
	}
	current.Read = *req.Read
	current.ReadVersion++
	return current, true, nil
}

func notificationFinish(page api.ProductNotificationPage, cursor productNotificationCursor) api.ProductNotificationPage {
	if len(page.Items) > api.ProductControlNotificationPageSize {
		page.Items = page.Items[:api.ProductControlNotificationPageSize]
		last := page.Items[len(page.Items)-1]
		cursor.ID, cursor.At = last.ID, last.OccurredAt
		raw, _ := json.Marshal(cursor)
		page.NextCursor = base64.RawURLEncoding.EncodeToString(raw)
	}
	return page
}
