package main

import (
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresschema"
)

const maxPostgresSchemaBaselineBytes = 8 << 20

type postgresSchemaSnapshot struct {
	SchemaVersion int                     `json:"schema_version"`
	Target        postgresSchemaTarget    `json:"target"`
	CapturedAt    time.Time               `json:"captured_at"`
	Objects       []postgresschema.Object `json:"objects"`
}

type postgresSchemaChange struct {
	postgresschema.ObjectKey
	Action string `json:"action"`
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
}

func readPostgresSchemaSnapshot(path string) (postgresSchemaSnapshot, error) {
	content, err := readHostingSetupFile(path, maxPostgresSchemaBaselineBytes)
	if err != nil {
		return postgresSchemaSnapshot{}, err
	}
	return decodePostgresSchemaSnapshot(content)
}

func decodePostgresSchemaSnapshot(content string) (postgresSchemaSnapshot, error) {
	var snapshot postgresSchemaSnapshot
	decoder := json.NewDecoder(strings.NewReader(content))
	decoder.DisallowUnknownFields()
	var trailing any
	if decoder.Decode(&snapshot) != nil || decoder.Decode(&trailing) != io.EOF ||
		snapshot.SchemaVersion != 1 || snapshot.CapturedAt.IsZero() ||
		snapshot.Target.DatabaseID == "" || snapshot.Target.AppID == "" || snapshot.Target.Namespace != "public" ||
		api.ValidateScope(snapshot.Target.Scope) != nil ||
		(snapshot.Target.Scope != api.DefaultEnvScope && (snapshot.Target.ProjectID == "" || snapshot.Target.EnvironmentID == "")) ||
		!postgresschema.ValidObjects(snapshot.Objects) {
		return snapshot, errors.New("invalid PostgreSQL schema baseline")
	}
	return snapshot, nil
}

func diffPostgresSchema(before, after []postgresschema.Object) []postgresSchemaChange {
	previous := make(map[postgresschema.ObjectKey]string, len(before))
	for _, object := range before {
		previous[object.ObjectKey] = object.Definition
	}
	changes := []postgresSchemaChange{}
	for _, object := range after {
		key := object.ObjectKey
		old, exists := previous[key]
		delete(previous, key)
		switch {
		case !exists:
			changes = append(changes, postgresSchemaChange{ObjectKey: key, Action: "added", After: object.Definition})
		case old != object.Definition:
			changes = append(changes, postgresSchemaChange{ObjectKey: key, Action: "changed", Before: old, After: object.Definition})
		}
	}
	for key, definition := range previous {
		changes = append(changes, postgresSchemaChange{ObjectKey: key, Action: "removed", Before: definition})
	}
	slices.SortFunc(changes, func(a, b postgresSchemaChange) int {
		return postgresschema.CompareKeys(a.ObjectKey, b.ObjectKey)
	})
	return changes
}
