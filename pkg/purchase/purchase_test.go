// adr: 20261231203032

package purchase

import (
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

var now = time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)

func policy(edit func(*Policy)) Policy {
	p := Policy{MaxPerPurchase: 1_000_000, MaxPerDay: 5_000_000, MaxPerMonth: 20_000_000, AskAbove: 100_000,
		Sellers: []string{"api.example.com", "*.data.example"}, ExpiresAt: now.AddDate(0, 0, 90)}
	if edit != nil {
		edit(&p)
	}
	return p
}

func offer(t *testing.T, address string, price int64) Offer {
	t.Helper()
	o, err := NewOffer("get", address, nil, "0xseller", "eip155:8453", "0xusdc", price)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func TestDecide(t *testing.T) {
	trusting := policy(func(p *Policy) { p.TrustListedSellers = true })
	for name, c := range map[string]struct {
		policies []Policy
		url      string
		price    int64
		when     Circumstances
		want     Verdict
		reason   string
	}{
		"small and listed":            {[]Policy{policy(nil)}, "https://api.example.com/a", 100_000, Circumstances{}, Allow, ""},
		"wildcard":                    {[]Policy{policy(nil)}, "https://eu.data.example/a", 1, Circumstances{}, Allow, ""},
		"wildcard is not its parent":  {[]Policy{policy(nil)}, "https://data.example/a", 1, Circumstances{}, Ask, ReasonSeller},
		"look-alike":                  {[]Policy{policy(nil)}, "https://api.example.com.evil.com/a", 1, Circumstances{}, Ask, ReasonSeller},
		"look-alike of a wildcard":    {[]Policy{policy(nil)}, "https://evildata.example/a", 1, Circumstances{}, Ask, ReasonSeller},
		"above the threshold":         {[]Policy{policy(nil)}, "https://api.example.com/a", 100_001, Circumstances{}, Ask, ReasonAskAbove},
		"above the highest price":     {[]Policy{policy(nil)}, "https://api.example.com/a", 1_000_001, Circumstances{}, Refuse, ReasonPrice},
		"no policy":                   {nil, "https://api.example.com/a", 1, Circumstances{}, Refuse, ReasonNoPolicy},
		"expired":                     {[]Policy{policy(func(p *Policy) { p.ExpiresAt = now })}, "https://api.example.com/a", 1, Circumstances{}, Refuse, ReasonPolicyExpired},
		"nothing set asks":            {[]Policy{{MaxPerPurchase: 10, ExpiresAt: now.Add(time.Hour)}}, "https://api.example.com/a", 1, Circumstances{}, Ask, ReasonSeller},
		"after outside content":       {[]Policy{policy(nil)}, "https://api.example.com/a", 1, Circumstances{OutsideContent: true}, Ask, ReasonOutsideContent},
		"trusted":                     {[]Policy{trusting}, "https://api.example.com/a", 1, Circumstances{OutsideContent: true}, Allow, ""},
		"trust needs every policy":    {[]Policy{trusting, policy(nil)}, "https://api.example.com/a", 1, Circumstances{OutsideContent: true}, Ask, ReasonOutsideContent},
		"trust is not for others":     {[]Policy{trusting}, "https://other.example/a", 1, Circumstances{OutsideContent: true}, Ask, ReasonSeller},
		"trust keeps the threshold":   {[]Policy{trusting}, "https://api.example.com/a", 100_001, Circumstances{OutsideContent: true}, Ask, ReasonAskAbove},
		"again always asks":           {[]Policy{trusting}, "https://api.example.com/a", 1, Circumstances{Again: true}, Ask, ReasonAgain},
		"a narrower policy refuses":   {[]Policy{policy(nil), policy(func(p *Policy) { p.MaxPerPurchase, p.AskAbove = 5, 5 })}, "https://api.example.com/a", 6, Circumstances{}, Refuse, ReasonPrice},
		"a refusal beats a question":  {[]Policy{policy(func(p *Policy) { p.Sellers = nil }), policy(func(p *Policy) { p.MaxPerPurchase, p.AskAbove = 5, 5 })}, "https://api.example.com/a", 6, Circumstances{Again: true}, Refuse, ReasonPrice},
		"a wider policy does not add": {[]Policy{policy(nil), policy(func(p *Policy) { p.Sellers = []string{"other.example"} })}, "https://other.example/a", 1, Circumstances{}, Ask, ReasonSeller},
	} {
		t.Run(name, func(t *testing.T) {
			got, reason := Decide(c.policies, offer(t, c.url, c.price), c.when, now)
			if got != c.want || reason != c.reason {
				t.Fatalf("got %s %q, want %s %q", got, reason, c.want, c.reason)
			}
		})
	}
}

func TestPolicyValidate(t *testing.T) {
	if err := policy(nil).Validate(false, now); err != nil {
		t.Fatal(err)
	}
	narrow := policy(func(p *Policy) { p.MaxPerDay, p.MaxPerMonth = 0, 0 })
	if err := narrow.Validate(true, now); err != nil {
		t.Fatalf("a narrower policy without totals: %v", err)
	}
	for name, edit := range map[string]func(*Policy){
		"no price":          func(p *Policy) { p.MaxPerPurchase = 0 },
		"price too high":    func(p *Policy) { p.MaxPerPurchase = api.AgentPurchaseMaxMicroUSD + 1 },
		"no day":            func(p *Policy) { p.MaxPerDay = 0 },
		"no month":          func(p *Policy) { p.MaxPerMonth = 0 },
		"threshold":         func(p *Policy) { p.AskAbove = p.MaxPerPurchase + 1 },
		"past":              func(p *Policy) { p.ExpiresAt = now },
		"too far":           func(p *Policy) { p.ExpiresAt = now.AddDate(0, 0, api.AgentPurchasePolicyMaxDays+1) },
		"every seller":      func(p *Policy) { p.Sellers = []string{"*"} },
		"a whole TLD":       func(p *Policy) { p.Sellers = []string{"*.com"} },
		"an address":        func(p *Policy) { p.Sellers = []string{"https://api.example.com"} },
		"upper case":        func(p *Policy) { p.Sellers = []string{"API.example.com"} },
		"a star in between": func(p *Policy) { p.Sellers = []string{"api.*.com"} },
	} {
		if policy(edit).Validate(false, now) == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestNewOffer(t *testing.T) {
	a := offer(t, "https://API.example.com:443/a?b=1", 5)
	if a.Seller != "api.example.com" || a.URL != "https://api.example.com/a?b=1" || a.Method != "GET" {
		t.Fatalf("offer %+v", a)
	}
	dearer := a
	dearer.MicroUSD, dearer.Recipient = 9, "0xother"
	if a.Fingerprint() != dearer.Fingerprint() {
		t.Error("a new price made it another thing")
	}
	if a.Fingerprint() == offer(t, "https://api.example.com/a?b=2", 5).Fingerprint() {
		t.Error("two addresses share a fingerprint")
	}
	for _, address := range []string{"http://api.example.com/", "https://u:p@api.example.com/", "https://api.example.com:8443/", "https:///a",
		"https://api.example.com/#x", "https://api.example.com./", "https://" + strings.Repeat("a", 64) + ".com/"} {
		if _, err := NewOffer("GET", address, nil, "r", "n", "a", 1); err == nil {
			t.Errorf("%s: accepted", address)
		}
	}
	if _, err := NewOffer("GET", "https://api.example.com/", nil, "r", "n", "a", 0); err == nil {
		t.Error("a free purchase was accepted")
	}
}

func TestAmounts(t *testing.T) {
	for in, want := range map[string]int64{"0.05": 50_000, "1": 1_000_000, "0.000001": 1, "12.5": 12_500_000, "0": 0} {
		if got, err := ParseUSD(in); err != nil || got != want {
			t.Errorf("%q is %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", ".5", "1.", "-1", "+1", "1e3", "0.0000001", "1,5", "$1", "1.2.3", "1234567890", " 1"} {
		if got, err := ParseUSD(in); err == nil {
			t.Errorf("%q was read as %d", in, got)
		}
	}
	for in, want := range map[int64]string{50_000: "$0.05", 1: "$0.000001", 1_000_000: "$1.00", 12_500_000: "$12.50", 1_230: "$0.00123"} {
		if got := FormatUSD(in); got != want {
			t.Errorf("%d is %s, want %s", in, got, want)
		}
	}
}

func TestListed(t *testing.T) {
	wide, narrow := Policy{Sellers: []string{"*.example.com"}}, Policy{Sellers: []string{"api.example.com"}}
	if !Listed([]Policy{wide, narrow}, "api.example.com") || Listed([]Policy{wide, narrow}, "www.example.com") || Listed(nil, "api.example.com") {
		t.Fatal("a seller is listed only when every policy lists it")
	}
}

func TestAddressHasOneSpelling(t *testing.T) {
	for _, in := range []string{"https://API.example.com", "https://api.example.com:443/"} {
		if u, err := Address(in); err != nil || u.String() != "https://api.example.com/" {
			t.Errorf("%s is %v, %v", in, u, err)
		}
	}
	if _, err := Address("https://api.example.com/" + strings.Repeat("a", 9000)); err == nil {
		t.Error("a very long address was accepted")
	}
}
