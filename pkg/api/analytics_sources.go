package api

import "time"

// Analytics event sources and export (ADR 20261205221000).

// Ingest key prefixes: a server key is a secret, a browser key is
// publishable.
const (
	AnalyticsServerKeyPrefix  = "gik_s_"
	AnalyticsBrowserKeyPrefix = "gik_p_"
)

// AnalyticsPlatformEventPrefix starts the names of events Gregale records
// itself (gregale.request); the ingest endpoints refuse it.
const AnalyticsPlatformEventPrefix = "gregale."

// AnalyticsRequestEvent is the event a request becomes when an environment
// turns request events on.
const AnalyticsRequestEvent = "gregale.request"

// CreateAnalyticsIngestKeyRequest creates an ingest key. Kind is server or
// browser; a browser key needs 1 to AnalyticsIngestKeyOriginsMax allowed
// origins (scheme://host[:port]).
type CreateAnalyticsIngestKeyRequest struct {
	Kind           string   `json:"kind"`
	Name           string   `json:"name"`
	AllowedOrigins []string `json:"allowed_origins,omitempty"`
}

// AnalyticsIngestKey is an ingest key as listed; Key is set only in the
// response that created it.
type AnalyticsIngestKey struct {
	ID             string     `json:"id"`
	Kind           string     `json:"kind"`
	Name           string     `json:"name"`
	KeyPrefix      string     `json:"key_prefix"`
	AllowedOrigins []string   `json:"allowed_origins"`
	CreatedAt      time.Time  `json:"created_at"`
	LastUsedAt     *time.Time `json:"last_used_at,omitempty"`
	Key            string     `json:"key,omitempty"`
}

// AnalyticsIngestKeyList lists an environment's active ingest keys.
type AnalyticsIngestKeyList struct {
	Keys []AnalyticsIngestKey `json:"keys"`
}

// AnalyticsSettings are an environment's analytics settings.
type AnalyticsSettings struct {
	RequestEvents bool       `json:"request_events"`
	UpdatedAt     *time.Time `json:"updated_at,omitempty"`
}

// UpdateAnalyticsSettingsRequest changes an environment's analytics
// settings; an omitted field keeps its value.
type UpdateAnalyticsSettingsRequest struct {
	RequestEvents *bool `json:"request_events,omitempty"`
}

// IngestEvent is one event sent to POST /v1/events: a FlagEvent whose
// customer is named by CustomerID or, instead, by the tenant's external
// reference. A browser key may leave both out when Subject is set: an
// anonymous visitor (ADR-20261220100138 §3).
type IngestEvent struct {
	FlagEvent
	CustomerRef string `json:"customer_ref,omitempty"`
}

// IngestEventsRequest is the body of POST /v1/events.
type IngestEventsRequest struct {
	Events []IngestEvent `json:"events"`
	// SentAt is the sender's clock when it sent the batch. When it is more
	// than AnalyticsClockTolerance off, the events' times are corrected by
	// the difference, so a device with a wrong clock does not lose them.
	SentAt time.Time `json:"sent_at,omitzero"`
	// Identities link anonymous identifiers to users
	// (ADR-20261220100138 §1), at most AnalyticsIdentitiesPerBatch.
	Identities []AnalyticsIdentify `json:"identities,omitempty"`
	// Profiles change users' profiles (ADR-20261220100138 §4), at most
	// AnalyticsProfilesPerBatch.
	Profiles []AnalyticsProfileSet `json:"profiles,omitempty"`
}

// AnalyticsIdentify says the anonymous identifier AnonymousID is the user
// Subject (ADR-20261220100138 §1). Both are opaque end-user identifiers
// like an event's subject; Gregale stores only their hashes. Subject
// queries then count the anonymous identifier's events as the user's.
type AnalyticsIdentify struct {
	AnonymousID string `json:"anonymous_id"`
	Subject     string `json:"subject"`
	// Properties are merged into the user's profile (§4): given keys are
	// set, the rest are kept.
	Properties map[string]string `json:"properties,omitempty"`
}

// AnalyticsProfileSet changes one user's profile (ADR-20261220100138 §4):
// up to AnalyticsProfilePropertiesMax current string properties, such as
// plan or company, that subject queries filter and break down by.
// Properties are set, Unset keys are removed and the rest are kept. Subject
// is the user, or an anonymous identifier linked to one; Gregale stores
// only its hash.
type AnalyticsProfileSet struct {
	Subject    string            `json:"subject"`
	Properties map[string]string `json:"properties,omitempty"`
	Unset      []string          `json:"unset,omitempty"`
}

// AnalyticsProfilesResult counts a batch's profile updates by outcome.
type AnalyticsProfilesResult struct {
	Updated int `json:"updated"`
	// UnknownSubject: a browser key named a subject that has no profile
	// and links to no user.
	UnknownSubject int `json:"unknown_subject"`
	// Limit: the environment already keeps its plan's number of profiles.
	Limit   int `json:"limit"`
	Invalid int `json:"invalid"`
	// DroppedKeys counts properties left out because the profile or the
	// environment already holds its maximum of keys.
	DroppedKeys int `json:"dropped_keys"`
}

// AnalyticsIdentitiesResult counts a batch's identities by outcome.
type AnalyticsIdentitiesResult struct {
	// Linked made or changed a link; Unchanged already held.
	Linked    int `json:"linked"`
	Unchanged int `json:"unchanged"`
	// Conflict: the anonymous identifier already links to another user and
	// a browser key cannot change it, or the link would merge two users.
	Conflict int `json:"conflict"`
	// Limit: the user already has AnalyticsAnonymousIDsPerSubject
	// anonymous identifiers.
	Limit   int `json:"limit"`
	Invalid int `json:"invalid"`
}

// AnalyticsExportEvent is one exported event (NDJSON line).
type AnalyticsExportEvent struct {
	ID   int64     `json:"id"`
	Name string    `json:"name"`
	At   time.Time `json:"at"`
	// CustomerID is left out for an anonymous visitor's event.
	CustomerID  string            `json:"customer_id,omitempty"`
	SubjectHash string            `json:"subject_hash,omitempty"`
	Value       int64             `json:"value"`
	Properties  map[string]string `json:"properties"`
	Flags       map[string]string `json:"flags"`
	Source      string            `json:"source"`
}

// AnalyticsExportNextCursorHeader names the next download page.
const AnalyticsExportNextCursorHeader = "X-Gregale-Next-Cursor"

// CreateAnalyticsExportDestinationRequest creates a bucket or webhook
// export. A bucket needs Endpoint, Bucket, AccessKeyID and SecretAccessKey
// (Region defaults to auto); a webhook needs URL and gets a signing secret.
type CreateAnalyticsExportDestinationRequest struct {
	Kind            string `json:"kind"`
	Name            string `json:"name"`
	Endpoint        string `json:"endpoint,omitempty"`
	Region          string `json:"region,omitempty"`
	Bucket          string `json:"bucket,omitempty"`
	Prefix          string `json:"prefix,omitempty"`
	AccessKeyID     string `json:"access_key_id,omitempty"`
	SecretAccessKey string `json:"secret_access_key,omitempty"`
	URL             string `json:"url,omitempty"`
}

// AnalyticsExportDestination is an export destination. SigningSecret is set
// only in the response that created a webhook destination.
type AnalyticsExportDestination struct {
	ID                 string            `json:"id"`
	Kind               string            `json:"kind"`
	Name               string            `json:"name"`
	Config             map[string]string `json:"config"`
	Enabled            bool              `json:"enabled"`
	ExportedThroughDay string            `json:"exported_through_day,omitempty"`
	CursorEventID      int64             `json:"cursor_event_id"`
	NextAttemptAt      time.Time         `json:"next_attempt_at"`
	LastSuccessAt      *time.Time        `json:"last_success_at,omitempty"`
	LastError          string            `json:"last_error,omitempty"`
	CreatedAt          time.Time         `json:"created_at"`
	SigningSecret      string            `json:"signing_secret,omitempty"`
}

// AnalyticsExportDestinationList lists an environment's export
// destinations.
type AnalyticsExportDestinationList struct {
	Destinations []AnalyticsExportDestination `json:"destinations"`
}

// AnalyticsHotStart is the first instant whose raw analytics events stay in
// Postgres (ADR 20261208165344): the start of the UTC day AnalyticsHotDays
// before now. Older days of a plan with a cold tier are archived.
func AnalyticsHotStart(now time.Time) time.Time {
	y, m, d := now.UTC().AddDate(0, 0, -AnalyticsHotDays).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}
