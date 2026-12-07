package api

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

// MaxPromotionPostgresSchemaBaselines fits the manifest in the preview URL
// and bounds the number of catalog reads requested by a preview.
const MaxPromotionPostgresSchemaBaselines = 36

const MaxPromotionPostgresSchemaManifestBytes = 6000

const (
	CodePromotionPostgresSchemaUnavailable = "promotion_postgres_schema_unavailable"
	CodePromotionPostgresSchemaNeedsReview = "promotion_postgres_schema_needs_review"
	CodePostgresSchemaCatalogLimit         = "postgres_schema_catalog_limit_exceeded"
)

type ProjectPromotionPostgresSchemaManifest struct {
	SchemaVersion int                                      `json:"schema_version"`
	ProjectID     string                                   `json:"project_id"`
	EnvironmentID string                                   `json:"environment_id"`
	Databases     []ProjectPromotionPostgresSchemaBaseline `json:"databases"`
}

type ProjectPromotionPostgresSchemaBaseline struct {
	DatabaseID string `json:"database_id"`
	SHA256     string `json:"sha256"`
}

func (m ProjectPromotionPostgresSchemaManifest) Valid() bool {
	if m.SchemaVersion != 1 || !canonicalPromotionSchemaID(m.ProjectID) || !canonicalPromotionSchemaID(m.EnvironmentID) ||
		len(m.Databases) == 0 || len(m.Databases) > MaxPromotionPostgresSchemaBaselines {
		return false
	}
	seen := make(map[string]bool, len(m.Databases))
	for _, database := range m.Databases {
		if !canonicalPromotionSchemaID(database.DatabaseID) || seen[database.DatabaseID] ||
			len(database.SHA256) != 64 || strings.ToLower(database.SHA256) != database.SHA256 {
			return false
		}
		if _, err := hex.DecodeString(database.SHA256); err != nil {
			return false
		}
		seen[database.DatabaseID] = true
	}
	return true
}

func canonicalPromotionSchemaID(value string) bool {
	id, err := uuid.Parse(value)
	return err == nil && id != uuid.Nil && id.String() == value
}

// Fingerprint binds the reviewed database digests to one named destination.
// Equivalent manifests have the same identity regardless of array order.
func (m ProjectPromotionPostgresSchemaManifest) Fingerprint() string {
	m.Databases = slices.Clone(m.Databases)
	slices.SortFunc(m.Databases, func(a, b ProjectPromotionPostgresSchemaBaseline) int {
		return cmp.Compare(a.DatabaseID, b.DatabaseID)
	})
	data, _ := json.Marshal(m)
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

type ProjectPromotionPostgresSchemaGate struct {
	ManifestSHA256 string                              `json:"manifest_sha256,omitempty"`
	Status         string                              `json:"status"`
	Code           string                              `json:"code"`
	NextStep       string                              `json:"next_step"`
	Databases      []ProjectPromotionPostgresSchemaRow `json:"databases"`
}

type ProjectPromotionPostgresSchemaObservation struct {
	CheckedAt time.Time                          `json:"checked_at"`
	Verdict   ProjectPromotionPostgresSchemaGate `json:"verdict"`
}

type ProjectPromotionPostgresSchemaReceipt struct {
	Admission ProjectPromotionPostgresSchemaObservation  `json:"admission"`
	Dispatch  *ProjectPromotionPostgresSchemaObservation `json:"dispatch,omitempty"`
}

// RequiresReview distinguishes drift and changed scope from evidence that
// can be collected again for the same promotion.
func (g ProjectPromotionPostgresSchemaGate) RequiresReview() bool {
	return g.Status == "drift" || g.Code == "postgres_schema_inventory_mismatch" ||
		g.Code == "postgres_schema_destination_mismatch" || g.Code == CodePostgresSchemaCatalogLimit
}

type ProjectPromotionPostgresSchemaRow struct {
	DatabaseID string `json:"database_id"`
	Status     string `json:"status"`
	Code       string `json:"code"`
}

// Matches verifies the shape of passing evidence. In particular, older
// servers that ignored the requested manifest cannot pass a gated preview.
func (g *ProjectPromotionPostgresSchemaGate) Matches(m ProjectPromotionPostgresSchemaManifest) bool {
	if g == nil || g.Status != "match" || len(g.Databases) != len(m.Databases) {
		return false
	}
	expected := make(map[string]bool, len(m.Databases))
	for _, database := range m.Databases {
		expected[database.DatabaseID] = true
	}
	for _, database := range g.Databases {
		if database.Status != "match" || !expected[database.DatabaseID] {
			return false
		}
		delete(expected, database.DatabaseID)
	}
	return len(expected) == 0
}
