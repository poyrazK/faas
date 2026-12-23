package managedpostgres

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
)

// ErrRestoreSwitchPlanChanged means a reviewed switch can no longer move the
// app's exact reviewed release and bindings.
var ErrRestoreSwitchPlanChanged = errors.New("reviewed restore switch changed")

// RestoreSwitchSourceHash fingerprints the database's current data and the
// binding identities the reviewer approved for the switch.
func RestoreSwitchSourceHash(source Database, bindings []Binding) string {
	type member struct {
		ID, Key    string
		Access     CredentialAccess
		State      BindingState
		Generation int64
		Previous   int64
	}
	pins := make([]member, 0, len(bindings))
	for _, b := range bindings {
		pins = append(pins, member{ID: b.ID, Key: b.EnvironmentKey, Access: b.Access, State: b.State,
			Generation: b.CredentialGeneration, Previous: b.RotationPreviousGeneration})
	}
	slices.SortFunc(pins, func(a, b member) int { return cmp.Compare(a.ID, b.ID) })
	raw, _ := json.Marshal(struct {
		ID, Backend, Fingerprint, Resource, Lineage string
		State                                       State
		Generation                                  int64
		Bindings                                    []member
	}{source.ID, source.BackendID, source.BackendFingerprint, source.ProviderResourceID, databaseDataResource(source),
		source.State, source.DesiredGeneration, pins})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
