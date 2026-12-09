package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Customer email sending pools and IP warm-up (ADR-20261209094951 §4).
// Operators change the policy hot through the customer_email_policy runtime
// setting; maild reads it with a runtime-config watcher.

// CustomerEmailPolicyKey is the runtime-config key of CustomerEmailPolicy.
const CustomerEmailPolicyKey = "customer_email_policy"

// Customer email pools. Every account starts in new; established is earned
// by age and a clean sending record (CustomerEmailTrust).
const (
	CustomerEmailPoolNew         = "new"
	CustomerEmailPoolEstablished = "established"
)

// Defaults of the customer_email_policy setting.
const (
	CustomerEmailEstablishedMinAgeDays     = 30
	CustomerEmailEstablishedMinDelivered   = 1_000
	CustomerEmailEstablishedMaxBounceBP    = 400 // 4%, in basis points
	CustomerEmailEstablishedMaxComplaintBP = 8   // 0.08%
	// CustomerEmailTrustWindowDays is the window the sending record covers.
	CustomerEmailTrustWindowDays     = 30
	CustomerEmailWarmupFirstDayPerIP = 200
	CustomerEmailWarmupMaxPerIP      = 50_000
	// CustomerEmailMaxPoolIPs bounds a pool's configured IP count.
	CustomerEmailMaxPoolIPs = 64

	// Abuse thresholds (ADR-20261209094951 §7): rates over a customer's
	// last AbuseWindowRecipients sends within AbuseWindowDays.
	CustomerEmailAbuseWindowRecipients = 1_000
	CustomerEmailAbuseWindowDays       = 7
	// CustomerEmailAbuseMinRecipients is the fewest sends a rate is judged on.
	CustomerEmailAbuseMinRecipients  = 100
	CustomerEmailAbuseWarnBounceBP   = 400 // 4%
	CustomerEmailAbuseWarnComplaint  = 8   // 0.08%
	CustomerEmailAbusePauseBounceBP  = 800 // 8%
	CustomerEmailAbusePauseComplaint = 30  // 0.3%
	// CustomerEmailRampFirstDay is a new sender's first-day recipient cap;
	// it doubles on each later sending day while the customer is not warned.
	CustomerEmailRampFirstDay = 100
)

// Customer email standing states. A customer with no standing row is in
// good standing. warned is informational; paused (automatic), suspended
// (operator kill switch) and held (account abuse signal) refuse new sends
// and hold queued mail until an operator resumes the customer.
const (
	CustomerEmailStandingWarned    = "warned"
	CustomerEmailStandingPaused    = "paused"
	CustomerEmailStandingSuspended = "suspended"
	CustomerEmailStandingHeld      = "held"
)

// CustomerEmailPolicy is the customer_email_policy value.
type CustomerEmailPolicy struct {
	Trust  CustomerEmailTrust           `json:"trust"`
	Warmup CustomerEmailWarmup          `json:"warmup"`
	Pools  map[string]CustomerEmailPool `json:"pools,omitempty"`
	Abuse  CustomerEmailAbuse           `json:"abuse"`
	Ramp   CustomerEmailRamp            `json:"ramp"`
}

// CustomerEmailAbuse is when a customer is warned or paused: hard bounce
// and complaint rates (basis points) over the last WindowRecipients sends
// within WindowDays, judged once at least MinRecipients were sent.
type CustomerEmailAbuse struct {
	WindowRecipients int `json:"window_recipients"`
	WindowDays       int `json:"window_days"`
	MinRecipients    int `json:"min_recipients"`
	WarnBounceBP     int `json:"warn_bounce_bp"`
	WarnComplaintBP  int `json:"warn_complaint_bp"`
	PauseBounceBP    int `json:"pause_bounce_bp"`
	PauseComplaintBP int `json:"pause_complaint_bp"`
}

// CustomerEmailRamp is a new sender's daily cap: FirstDay on its first
// sending day, doubling on each later sending day up to the tenant daily
// limit. A warned customer's cap stops doubling.
type CustomerEmailRamp struct {
	FirstDay int `json:"first_day"`
}

// CustomerEmailTrust is when an account moves to the established pool: at
// least MinAgeDays old, with at least MinDelivered emails sent over the
// last CustomerEmailTrustWindowDays and bounce and complaint rates under
// the maxima (basis points of those sent).
type CustomerEmailTrust struct {
	MinAgeDays     int `json:"min_age_days"`
	MinDelivered   int `json:"min_delivered"`
	MaxBounceBP    int `json:"max_bounce_bp"`
	MaxComplaintBP int `json:"max_complaint_bp"`
}

// CustomerEmailWarmup is the per-IP daily volume of a warming pool: day 1
// allows FirstDayPerIP, and each later day doubles it up to MaxPerIP.
type CustomerEmailWarmup struct {
	FirstDayPerIP int `json:"first_day_per_ip"`
	MaxPerIP      int `json:"max_per_ip"`
}

// CustomerEmailPool is one pool's IPs. A pool with WarmupStartedOn (a UTC
// date, YYYY-MM-DD) is warming from that day; without one it is uncapped.
type CustomerEmailPool struct {
	IPs             int    `json:"ips"`
	WarmupStartedOn string `json:"warmup_started_on,omitempty"`
}

// DefaultCustomerEmailPolicy is the policy with nothing overridden: ADR
// trust thresholds and warm-up schedule, and no warming pool.
func DefaultCustomerEmailPolicy() CustomerEmailPolicy {
	return CustomerEmailPolicy{
		Trust: CustomerEmailTrust{MinAgeDays: CustomerEmailEstablishedMinAgeDays, MinDelivered: CustomerEmailEstablishedMinDelivered,
			MaxBounceBP: CustomerEmailEstablishedMaxBounceBP, MaxComplaintBP: CustomerEmailEstablishedMaxComplaintBP},
		Warmup: CustomerEmailWarmup{FirstDayPerIP: CustomerEmailWarmupFirstDayPerIP, MaxPerIP: CustomerEmailWarmupMaxPerIP},
		Abuse: CustomerEmailAbuse{WindowRecipients: CustomerEmailAbuseWindowRecipients, WindowDays: CustomerEmailAbuseWindowDays,
			MinRecipients: CustomerEmailAbuseMinRecipients, WarnBounceBP: CustomerEmailAbuseWarnBounceBP, WarnComplaintBP: CustomerEmailAbuseWarnComplaint,
			PauseBounceBP: CustomerEmailAbusePauseBounceBP, PauseComplaintBP: CustomerEmailAbusePauseComplaint},
		Ramp: CustomerEmailRamp{FirstDay: CustomerEmailRampFirstDay},
	}
}

// CustomerEmailPolicyDefaultJSON is the setting's catalog default.
func CustomerEmailPolicyDefaultJSON() json.RawMessage {
	raw, _ := json.Marshal(DefaultCustomerEmailPolicy())
	return raw
}

// ParseCustomerEmailPolicy reads the setting. Fields left out keep their
// defaults; unknown fields are refused.
func ParseCustomerEmailPolicy(raw json.RawMessage) (CustomerEmailPolicy, error) {
	p := DefaultCustomerEmailPolicy()
	if len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return p, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return CustomerEmailPolicy{}, fmt.Errorf("customer email policy: %w", err)
	}
	return p, p.validate()
}

func (p CustomerEmailPolicy) validate() error {
	t, w, a := p.Trust, p.Warmup, p.Abuse
	switch {
	case a.WindowRecipients < 1 || a.WindowRecipients > 1_000_000 || a.WindowDays < 1 || a.WindowDays > 90:
		return errors.New("customer email policy: abuse.window_recipients must be 1..1000000 and window_days 1..90")
	case a.MinRecipients < 1 || a.MinRecipients > a.WindowRecipients:
		return errors.New("customer email policy: abuse.min_recipients must be 1..window_recipients")
	case a.WarnBounceBP < 1 || a.PauseBounceBP < a.WarnBounceBP || a.PauseBounceBP > 10_000 ||
		a.WarnComplaintBP < 1 || a.PauseComplaintBP < a.WarnComplaintBP || a.PauseComplaintBP > 10_000:
		return errors.New("customer email policy: abuse needs 1 <= warn_*_bp <= pause_*_bp <= 10000")
	case p.Ramp.FirstDay < 1 || p.Ramp.FirstDay > CustomerMailMaxDailyRecipients:
		return fmt.Errorf("customer email policy: ramp.first_day must be 1..%d", CustomerMailMaxDailyRecipients)
	case t.MinAgeDays < 0 || t.MinAgeDays > 365:
		return errors.New("customer email policy: trust.min_age_days must be 0..365")
	case t.MinDelivered < 0 || t.MinDelivered > 10_000_000:
		return errors.New("customer email policy: trust.min_delivered must be 0..10000000")
	case t.MaxBounceBP < 1 || t.MaxBounceBP > 10_000 || t.MaxComplaintBP < 1 || t.MaxComplaintBP > 10_000:
		return errors.New("customer email policy: trust.max_bounce_bp and max_complaint_bp must be 1..10000")
	case w.FirstDayPerIP < 1 || w.MaxPerIP < w.FirstDayPerIP || w.MaxPerIP > 10_000_000:
		return errors.New("customer email policy: warmup needs 1 <= first_day_per_ip <= max_per_ip <= 10000000")
	}
	for name, pool := range p.Pools {
		if name != CustomerEmailPoolNew && name != CustomerEmailPoolEstablished {
			return fmt.Errorf("customer email policy: unknown pool %q; use new or established", name)
		}
		if pool.IPs < 1 || pool.IPs > CustomerEmailMaxPoolIPs {
			return fmt.Errorf("customer email policy: pool %q: ips must be 1..%d", name, CustomerEmailMaxPoolIPs)
		}
		if pool.WarmupStartedOn != "" {
			if _, err := time.Parse(time.DateOnly, pool.WarmupStartedOn); err != nil {
				return fmt.Errorf("customer email policy: pool %q: warmup_started_on must be a date such as 2026-12-15", name)
			}
		}
	}
	return nil
}

// PoolDailyCap is how many recipients pool may submit on the UTC day of
// now. ok is false when the pool is not warming and so uncapped.
func (p CustomerEmailPolicy) PoolDailyCap(pool string, now time.Time) (limit int64, ok bool) {
	cfg, found := p.Pools[pool]
	if !found || cfg.WarmupStartedOn == "" {
		return 0, false
	}
	start, err := time.Parse(time.DateOnly, cfg.WarmupStartedOn)
	if err != nil {
		return 0, false
	}
	day := now.UTC().Truncate(24 * time.Hour)
	perIP := int64(p.Warmup.FirstDayPerIP)
	for d := start; d.Before(day) && perIP < int64(p.Warmup.MaxPerIP); d = d.AddDate(0, 0, 1) {
		perIP *= 2
	}
	perIP = min(perIP, int64(p.Warmup.MaxPerIP))
	return perIP * int64(cfg.IPs), true
}

// Established reports whether an account of age with this sending record
// over the trust window belongs in the established pool. sent counts
// recipients handed to the relay; bounced and complained are subsets, and
// delivered is sent less bounced.
func (t CustomerEmailTrust) Established(age time.Duration, sent, bounced, complained int64) bool {
	if age < time.Duration(t.MinAgeDays)*24*time.Hour || sent == 0 || sent-bounced < int64(t.MinDelivered) {
		return false
	}
	return bounced*10_000 < sent*int64(t.MaxBounceBP) && complained*10_000 < sent*int64(t.MaxComplaintBP)
}

// Standing judges a customer's recent sending record: samples sends, of
// which bounces hard-bounced and complaints drew a complaint. It returns
// CustomerEmailStandingPaused or CustomerEmailStandingWarned with the
// reason (bounce_rate or complaint_rate), or "" when the record is clean or
// too small to judge.
func (a CustomerEmailAbuse) Standing(samples, bounces, complaints int64) (state, reason string) {
	if samples == 0 || samples < int64(a.MinRecipients) {
		return "", ""
	}
	over := func(n int64, bp int) bool { return n*10_000 >= samples*int64(bp) }
	switch {
	case over(complaints, a.PauseComplaintBP):
		return CustomerEmailStandingPaused, "complaint_rate"
	case over(bounces, a.PauseBounceBP):
		return CustomerEmailStandingPaused, "bounce_rate"
	case over(complaints, a.WarnComplaintBP):
		return CustomerEmailStandingWarned, "complaint_rate"
	case over(bounces, a.WarnBounceBP):
		return CustomerEmailStandingWarned, "bounce_rate"
	}
	return "", ""
}
