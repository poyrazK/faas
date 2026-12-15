// Package postgresschema parses and hashes the version 1 public-schema catalog.
package postgresschema

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
)

const maxObjects = 999 // The schema marker occupies one of the 1000 catalog rows.

type ObjectKey struct {
	Kind     string `json:"kind"`
	Relation string `json:"relation"`
	Name     string `json:"name,omitempty"`
}

type Object struct {
	ObjectKey
	Definition string `json:"definition"`
}

func ParseCatalog(databaseID string, result api.ManagedPostgresQueryResponse) ([]Object, error) {
	invalid := errors.New("invalid or incomplete PostgreSQL schema catalog")
	if result.DatabaseID != databaseID || result.Truncated || result.RowCount != len(result.Rows) ||
		result.RowCount < 1 || result.RowCount > maxObjects+1 ||
		!slices.EqualFunc(result.Columns, []string{"kind", "relation", "name", "definition"}, func(got api.ManagedPostgresQueryColumn, want string) bool {
			return got.Name == want
		}) {
		return nil, invalid
	}
	objects := make([]Object, 0, result.RowCount-1)
	foundSchema := false
	for _, row := range result.Rows {
		if len(row) != 4 || slices.Contains(row, nil) {
			return nil, invalid
		}
		kind, relation, name, definition := *row[0], *row[1], *row[2], *row[3]
		if kind == "schema" {
			if foundSchema || relation != "" || name != "public" || definition != "" {
				return nil, invalid
			}
			foundSchema = true
			continue
		}
		objects = append(objects, Object{ObjectKey{kind, relation, name}, definition})
	}
	if !foundSchema || !ValidObjects(objects) {
		return nil, invalid
	}
	slices.SortFunc(objects, compareObjects)
	return objects, nil
}

func ValidObjects(objects []Object) bool {
	if objects == nil || len(objects) > maxObjects {
		return false
	}
	seen := make(map[ObjectKey]bool, len(objects))
	for _, object := range objects {
		key := object.ObjectKey
		if key.Relation == "" || len(key.Relation) > 63 || len(key.Name) > 63 || object.Definition == "" || seen[key] {
			return false
		}
		switch key.Kind {
		case "relation":
			if key.Name != "" || !slices.Contains([]string{"r", "p", "v", "m", "f"}, object.Definition) {
				return false
			}
		case "column", "primary_key", "index":
			if key.Name == "" {
				return false
			}
		default:
			return false
		}
		seen[key] = true
	}
	for key := range seen {
		if !seen[ObjectKey{Kind: "relation", Relation: key.Relation}] {
			return false
		}
	}
	return true
}

func CompareKeys(a, b ObjectKey) int {
	return cmp.Or(cmp.Compare(a.Relation, b.Relation), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Name, b.Name))
}

func compareObjects(a, b Object) int {
	return CompareKeys(a.ObjectKey, b.ObjectKey)
}

// Digest hashes canonical object metadata. Scope is checked independently
// against the immutable project, environment, and database IDs in a manifest.
func Digest(objects []Object) string {
	objects = slices.Clone(objects)
	slices.SortFunc(objects, compareObjects)
	body, _ := json.Marshal(objects)
	return fmt.Sprintf("%x", sha256.Sum256(body))
}
