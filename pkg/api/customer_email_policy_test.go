package api

import (
	"encoding/json"
	"testing"
	"time"
)

// adr: 20261209094951

func TestCustomerEmailPolicyParse(t *testing.T) {
	p, err := ParseCustomerEmailPolicy(nil)
	if err != nil || p.Trust.MinAgeDays != 30 || p.Trust.MinDelivered != 1000 || p.Trust.MaxBounceBP != 400 || p.Trust.MaxComplaintBP != 8 ||
		p.Warmup.FirstDayPerIP != 200 || p.Warmup.MaxPerIP != 50_000 || len(p.Pools) != 0 {
		t.Fatal(p, err)
	}
	if a := p.Abuse; a.WindowRecipients != 1000 || a.WindowDays != 7 || a.WarnBounceBP != 400 || a.WarnComplaintBP != 8 ||
		a.PauseBounceBP != 800 || a.PauseComplaintBP != 30 || p.Ramp.FirstDay != 100 {
		t.Fatal("abuse defaults are not ADR §7's", p.Abuse, p.Ramp)
	}
	if def, err := ParseCustomerEmailPolicy(CustomerEmailPolicyDefaultJSON()); err != nil || def.Trust != p.Trust || def.Warmup != p.Warmup || def.Abuse != p.Abuse || def.Ramp != p.Ramp {
		t.Fatal("catalog default does not parse to the defaults", def, err)
	}
	p, err = ParseCustomerEmailPolicy(json.RawMessage(`{"trust":{"min_age_days":7},"pools":{"new":{"ips":2,"warmup_started_on":"2026-12-15"}}}`))
	if err != nil || p.Trust.MinAgeDays != 7 || p.Trust.MinDelivered != 1000 || p.Pools["new"].IPs != 2 {
		t.Fatal("partial override", p, err)
	}
	for _, bad := range []string{
		`{"unknown":1}`, `{"trust":{"min_age_days":-1}}`, `{"trust":{"max_bounce_bp":0}}`,
		`{"warmup":{"first_day_per_ip":500,"max_per_ip":100}}`, `{"pools":{"dedicated":{"ips":1}}}`,
		`{"pools":{"new":{"ips":0}}}`, `{"pools":{"new":{"ips":1,"warmup_started_on":"15/12/2026"}}}`, `[]`,
		`{"abuse":{"warn_bounce_bp":900}}`, `{"abuse":{"pause_complaint_bp":5}}`, `{"abuse":{"min_recipients":2000}}`,
		`{"abuse":{"window_days":0}}`, `{"ramp":{"first_day":0}}`,
	} {
		if _, err := ParseCustomerEmailPolicy(json.RawMessage(bad)); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}

func TestCustomerEmailPoolDailyCap(t *testing.T) {
	p := DefaultCustomerEmailPolicy()
	p.Pools = map[string]CustomerEmailPool{"new": {IPs: 2, WarmupStartedOn: "2026-12-15"}, "established": {IPs: 2}}
	day := func(d int) time.Time { return time.Date(2026, 12, 15+d, 13, 0, 0, 0, time.UTC) }
	for d, want := range map[int]int64{-1: 400, 0: 400, 1: 800, 2: 1600, 7: 51_200, 8: 100_000, 30: 100_000} {
		if got, ok := p.PoolDailyCap("new", day(d)); !ok || got != want {
			t.Fatalf("day %d cap = %d %v, want %d", d, got, ok, want)
		}
	}
	if _, ok := p.PoolDailyCap("established", day(0)); ok {
		t.Fatal("a pool without warm-up is capped")
	}
	if _, ok := p.PoolDailyCap("unknown", day(0)); ok {
		t.Fatal("an unconfigured pool is capped")
	}
}

func TestCustomerEmailTrustEstablished(t *testing.T) {
	trust := DefaultCustomerEmailPolicy().Trust
	month := 31 * 24 * time.Hour
	cases := []struct {
		name                     string
		age                      time.Duration
		sent, bounced, complaint int64
		want                     bool
	}{
		{"clean", month, 2000, 10, 0, true},
		{"too young", 29 * 24 * time.Hour, 2000, 0, 0, false},
		{"too few delivered", month, 1005, 10, 0, false},
		{"bounce at 4%", month, 2000, 80, 0, false},
		{"bounce just under 4%", month, 2000, 79, 0, true},
		{"complaints at 0.08%", month, 10_000, 0, 8, false},
		{"no history", month, 0, 0, 0, false},
	}
	for _, tc := range cases {
		if got := trust.Established(tc.age, tc.sent, tc.bounced, tc.complaint); got != tc.want {
			t.Errorf("%s: established = %v", tc.name, got)
		}
	}
}
