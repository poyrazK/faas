package apidserver

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/cursor"
)

type projectReleaseChangeKey struct {
	At   time.Time                    `json:"at"`
	Kind api.ProjectReleaseChangeKind `json:"kind"`
	ID   string                       `json:"id"`
}

type projectReleaseChangeCursor struct {
	Version     int                          `json:"v"`
	Project     string                       `json:"project"`
	Environment string                       `json:"environment"`
	Baseline    string                       `json:"baseline"`
	Target      string                       `json:"target"`
	Through     string                       `json:"through,omitempty"`
	Filter      api.ProjectReleaseChangeKind `json:"filter,omitempty"`
	Before      projectReleaseChangeKey      `json:"before"`
}

func releaseChangeKey(event api.ProjectReleaseChangeEvent) projectReleaseChangeKey {
	return projectReleaseChangeKey{At: event.RecordedAt, Kind: event.Kind, ID: event.ID}
}

func releaseChangeNumericKind(kind api.ProjectReleaseChangeKind) bool {
	return kind == api.ProjectReleaseChangeConfig || kind == api.ProjectReleaseChangeFlag || kind == api.ProjectReleaseChangeGateway
}

func compareReleaseChangeKeys(a, b projectReleaseChangeKey) int {
	if order := cmp.Or(a.At.Compare(b.At), cmp.Compare(a.Kind, b.Kind)); order != 0 {
		return order
	}
	if releaseChangeNumericKind(a.Kind) {
		// The numeric IDs are canonical positive decimal strings.
		return cmp.Or(cmp.Compare(len(a.ID), len(b.ID)), cmp.Compare(a.ID, b.ID))
	}
	return cmp.Compare(a.ID, b.ID)
}

func decodeProjectReleaseChangeCursor(raw string, scope projectReleaseChangeCursor) (projectReleaseChangeKey, error) {
	if raw == "" {
		return projectReleaseChangeKey{}, nil
	}
	decoded, err := parseProjectReleaseChangeCursor(raw)
	if err != nil {
		return projectReleaseChangeKey{}, err
	}
	return decoded.keyFor(scope)
}

var errProjectReleaseChangeCursor = fmt.Errorf("change_before must be a cursor for this activation window and change kind")

func parseProjectReleaseChangeCursor(raw string) (projectReleaseChangeCursor, error) {
	var decoded projectReleaseChangeCursor
	if len(raw) > 2048 {
		return decoded, errProjectReleaseChangeCursor
	}
	data, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return decoded, errProjectReleaseChangeCursor
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return decoded, errProjectReleaseChangeCursor
	}
	return decoded, nil
}

func (decoded projectReleaseChangeCursor) keyFor(scope projectReleaseChangeCursor) (projectReleaseChangeKey, error) {
	key := decoded.Before
	decoded.Before = projectReleaseChangeKey{}
	if decoded != scope || key.At.IsZero() || !key.Kind.Valid() || scope.Filter != "" && scope.Filter != key.Kind {
		return projectReleaseChangeKey{}, errProjectReleaseChangeCursor
	}
	if releaseChangeNumericKind(key.Kind) {
		id, err := strconv.ParseInt(key.ID, 10, 64)
		if err != nil || id <= 0 || strconv.FormatInt(id, 10) != key.ID {
			return projectReleaseChangeKey{}, errProjectReleaseChangeCursor
		}
	} else if id, err := uuid.Parse(key.ID); err != nil || id.String() != key.ID {
		return projectReleaseChangeKey{}, errProjectReleaseChangeCursor
	}
	return key, nil
}

func (scope projectReleaseChangeCursor) encode(key projectReleaseChangeKey) string {
	scope.Before = key
	raw, err := json.Marshal(scope)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

// Each source seeks in its own native order. At the shared timestamp or within
// the same source, translate the global key into its exclusive source boundary.
func (k projectReleaseChangeKey) beforeUUID(kind api.ProjectReleaseChangeKind) cursor.Key {
	if k.At.IsZero() {
		return cursor.Key{}
	}
	id := k.ID
	if kind < k.Kind {
		id = "ffffffff-ffff-ffff-ffff-ffffffffffff"
	} else if kind > k.Kind {
		id = "00000000-0000-0000-0000-000000000000"
	}
	return cursor.Key{CreatedAt: k.At, ID: id}
}

func (k projectReleaseChangeKey) beforeNumber(kind api.ProjectReleaseChangeKind) int64 {
	if k.At.IsZero() || kind > k.Kind {
		return 0
	}
	if kind < k.Kind {
		return math.MaxInt64
	}
	id, _ := strconv.ParseInt(k.ID, 10, 64)
	return id
}

func readProjectReleaseChangeOptions(query url.Values) (bool, api.ProjectReleaseChangeKind, string, error) {
	mode := strings.TrimSpace(query.Get("change_timeline"))
	if mode != "" && mode != "true" && mode != "false" {
		return false, "", "", fmt.Errorf("change_timeline must be true or false")
	}
	kind := api.ProjectReleaseChangeKind(strings.TrimSpace(query.Get("change_kind")))
	before := strings.TrimSpace(query.Get("change_before"))
	if (kind != "" || before != "") && mode != "true" {
		return false, "", "", fmt.Errorf("change_kind and change_before require change_timeline")
	}
	if kind != "" && !kind.Valid() {
		return false, "", "", fmt.Errorf("change_kind must be activation, config, flag, gateway, sealed, or workload_config")
	}
	return mode == "true", kind, before, nil
}
