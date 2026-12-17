package productcontrol

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

// Customer API keys (ADR-20261216185411).

// KeyPermissions are the only permissions a key may hold.
var KeyPermissions = []api.ProductPermission{api.ProductPermissionViewWork, api.ProductPermissionRunWork, api.ProductPermissionViewBilling}

var (
	keyPrefix = regexp.MustCompile(`^gpk_[0-9a-f]{8}$`)
	keyToken  = regexp.MustCompile(`^(gpk_[0-9a-f]{8})_([A-Za-z0-9_-]{43})$`)
)

// ValidKeyPrefix reports whether prefix is a key's public prefix.
func ValidKeyPrefix(prefix string) bool { return keyPrefix.MatchString(prefix) }

// NewKey returns a fresh credential, its public prefix and the hex SHA-256
// that is all the store keeps.
func NewKey() (token, prefix, hash string, err error) {
	var id [4]byte
	var secret [32]byte
	if _, err = rand.Read(id[:]); err != nil {
		return "", "", "", fmt.Errorf("product key prefix: %w", err)
	}
	if _, err = rand.Read(secret[:]); err != nil {
		return "", "", "", fmt.Errorf("product key secret: %w", err)
	}
	prefix = api.ProductCustomerKeyPrefix + hex.EncodeToString(id[:])
	token = prefix + "_" + base64.RawURLEncoding.EncodeToString(secret[:])
	return token, prefix, KeyHash(token), nil
}

// KeyHash is the stored digest of a credential.
func KeyHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// ParseKey splits a presented credential into its prefix. ok is false for
// anything that is not a well-formed key.
func ParseKey(token string) (prefix string, ok bool) {
	m := keyToken.FindStringSubmatch(token)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// KeyExpiry resolves a requested lifetime in days.
func KeyExpiry(days int, now time.Time) (time.Time, error) {
	if days == 0 {
		days = api.ProductControlKeyDefaultDays
	}
	if days < 1 || days > api.ProductControlKeyMaxDays {
		return time.Time{}, fmt.Errorf("expires_in_days must be between 1 and %d", api.ProductControlKeyMaxDays)
	}
	return now.UTC().Add(time.Duration(days) * 24 * time.Hour).Truncate(time.Second), nil
}

// ValidKeyName accepts a printable name of up to the byte limit.
func ValidKeyName(name string) bool {
	if name == "" || len(name) > api.ProductControlKeyNameMaxBytes || !utf8.ValidString(name) || strings.TrimSpace(name) != name {
		return false
	}
	for _, r := range name {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

// ValidateKeyCreate checks a request against the creator's permissions and
// the catalog's features. It returns the permissions in canonical order.
func ValidateKeyCreate(req api.ProductCustomerKeyCreate, creator api.ProductPermissions, features map[string]api.ProductFeature) ([]api.ProductPermission, error) {
	if !ValidKeyName(req.Name) {
		return nil, fmt.Errorf("name must be 1 to %d printable bytes without surrounding spaces", api.ProductControlKeyNameMaxBytes)
	}
	if len(req.Permissions) == 0 {
		return nil, errors.New("permissions must name at least one of work:read, work:run, billing:read")
	}
	asked := KeyPermissionSet(req.Permissions)
	for _, p := range req.Permissions {
		if !slices.Contains(KeyPermissions, p) {
			return nil, fmt.Errorf("a key may hold only work:read, work:run and billing:read, not %q", p)
		}
	}
	if asked.ViewWork && !creator.ViewWork || asked.RunWork && !creator.RunWork || asked.ViewBilling && !creator.ViewBilling {
		return nil, errors.New("a key may not hold a permission your role does not have")
	}
	if len(req.Features) > api.ProductControlMaxFeatures {
		return nil, fmt.Errorf("features may name at most %d features", api.ProductControlMaxFeatures)
	}
	seen := map[string]bool{}
	for _, f := range req.Features {
		if _, ok := features[f]; !ok || seen[f] {
			return nil, fmt.Errorf("feature %q is not offered or is repeated", f)
		}
		seen[f] = true
	}
	if len(req.Features) > 0 && !asked.RunWork {
		return nil, errors.New("a feature list needs work:run")
	}
	if c := req.MonthlyStarts; c != nil && (*c < 1 || *c > api.ProductControlMaxMonthlyStarts) {
		return nil, fmt.Errorf("monthly_starts must be between 1 and %d", api.ProductControlMaxMonthlyStarts)
	}
	if c := req.MonthlyUnits; c != nil && (*c < 1 || *c > api.ProductControlMaxMonthlyUnits) {
		return nil, fmt.Errorf("monthly_units must be between 1 and %d", api.ProductControlMaxMonthlyUnits)
	}
	if (req.MonthlyStarts != nil || req.MonthlyUnits != nil) && !asked.RunWork {
		return nil, errors.New("monthly caps need work:run")
	}
	return KeyPermissionList(asked), nil
}

// KeyPermissionSet folds a key's permission list. work:run implies
// work:read, as it does for roles.
func KeyPermissionSet(list []api.ProductPermission) api.ProductPermissions {
	var out api.ProductPermissions
	for _, p := range list {
		switch p {
		case api.ProductPermissionViewWork:
			out.ViewWork = true
		case api.ProductPermissionRunWork:
			out.ViewWork, out.RunWork = true, true
		case api.ProductPermissionViewBilling:
			out.ViewBilling = true
		}
	}
	return out
}

// KeyPermissionList is the canonical list form of a key's permissions.
func KeyPermissionList(p api.ProductPermissions) []api.ProductPermission {
	out := []api.ProductPermission{}
	if p.ViewWork {
		out = append(out, api.ProductPermissionViewWork)
	}
	if p.RunWork {
		out = append(out, api.ProductPermissionRunWork)
	}
	if p.ViewBilling {
		out = append(out, api.ProductPermissionViewBilling)
	}
	return out
}

// KeyAccess is what a key may do now: its own permissions cut to what its
// creator's role holds under the current policy.
func KeyAccess(policy *api.ProductAccessPolicy, creatorRole string, key []api.ProductPermission) api.ProductPermissions {
	role, own := EffectiveAccess(policy, creatorRole), KeyPermissionSet(key)
	return api.ProductPermissions{ViewWork: role.ViewWork && own.ViewWork, RunWork: role.RunWork && own.RunWork, ViewBilling: role.ViewBilling && own.ViewBilling}
}

// KeyAllowsFeature reports whether a key's feature list admits feature.
func KeyAllowsFeature(features []string, feature string) bool {
	return len(features) == 0 || slices.Contains(features, feature)
}
