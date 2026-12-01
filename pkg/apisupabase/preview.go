// Package apisupabase defines the narrow configuration contract for the staging
// fixture. No URL passed by a caller is fetched by the control plane.
package apisupabase

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
)

const BindingKey = "SUPABASE_PREVIEW_TARGET"

var (
	refPattern = regexp.MustCompile(`^[a-z0-9]{20}$`)
	keyPattern = regexp.MustCompile(`^sb_publishable_[A-Za-z0-9_-]{20,200}$`)
)

type Target struct {
	ProjectRef     string `json:"project_ref"`
	ProductionRef  string `json:"production_ref"`
	PublishableKey string `json:"publishable_key"`
	PRNumber       int    `json:"pr_number"`
}

func (t Target) Valid() bool {
	return ValidRef(t.ProjectRef) && ValidRef(t.ProductionRef) &&
		t.PRNumber > 0 && keyPattern.MatchString(t.PublishableKey)
}

func ValidRef(ref string) bool { return refPattern.MatchString(ref) }

func ReadTarget(value string) (Target, bool) {
	var target Target
	if json.Unmarshal([]byte(value), &target) != nil || !target.Valid() {
		return Target{}, false
	}
	// The original generic env batch is stored as-is. Require the narrow
	// canonical representation so no extra fields or duplicate keys can
	// carry material that was not reviewed or validated above.
	canonical, err := json.Marshal(target)
	if err != nil || string(canonical) != value {
		return Target{}, false
	}
	return target, true
}

// CloudProjectRef only accepts the canonical HTTPS project origin. For custom
// domains or opaque runtime-only values the flow cannot rule out production.
func CloudProjectRef(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Host != u.Hostname() ||
		(u.Path != "" && u.Path != "/") || u.RawPath != "" || u.RawQuery != "" ||
		u.ForceQuery || u.Fragment != "" || !strings.HasSuffix(u.Host, ".supabase.co") {
		return ""
	}
	ref := strings.TrimSuffix(u.Host, ".supabase.co")
	if !ValidRef(ref) {
		return ""
	}
	return ref
}
