package orgmoves

import (
	"fmt"
	"slices"
	"strings"
)

// ConvertMail is one security mail a conversion sends: Change is the text
// for AccountID.
type ConvertMail struct {
	AccountID string
	Change    string
}

// Changed reports whether the conversion moved or revoked anything. A
// conversion run again after a failed deletion moves nothing and records
// nothing new.
func (c Conversion) Changed() bool {
	return len(c.Response.Moves) > 0 || len(c.RevokedKeys) > 0
}

// Mails lists what a committed conversion tells people (ADR-20261204061753):
// one summary to the actor, not one mail per move, naming what moved and the
// actor's own revoked keys; and one mail to each other creator of a revoked
// key, naming their keys. actorLabel is how the mails name the actor.
func (c Conversion) Mails(actorID, actorLabel string) []ConvertMail {
	keys := revokedKeyLabels(c)
	moved := make([]string, 0, len(c.Response.Moves))
	for _, m := range c.Response.Moves {
		moved = append(moved, m.Kind+" "+m.Name)
	}
	summary := fmt.Sprintf("%s converted the organization to their personal account %s; moved: %s",
		actorLabel, c.Response.PersonalOrg, orNone(moved))
	if mine := keys[actorID]; len(mine) > 0 {
		summary += "; revoked API keys: " + strings.Join(mine, ", ")
	}
	out := []ConvertMail{{AccountID: actorID, Change: summary}}
	others := make([]string, 0, len(keys))
	for id := range keys {
		if id != actorID {
			others = append(others, id)
		}
	}
	slices.Sort(others)
	for _, id := range others {
		out = append(out, ConvertMail{AccountID: id, Change: fmt.Sprintf(
			"%s converted the organization to a personal account; API keys you created for it were revoked: %s",
			actorLabel, strings.Join(keys[id], ", "))})
	}
	return out
}

// revokedKeyLabels groups the revoked keys' labels by creator.
func revokedKeyLabels(c Conversion) map[string][]string {
	out := map[string][]string{}
	for _, k := range c.RevokedKeys {
		label := k.Label
		if label == "" {
			label = "(unnamed key)"
		}
		out[k.AccountID] = append(out[k.AccountID], label)
	}
	return out
}

func orNone(items []string) string {
	if len(items) == 0 {
		return "nothing"
	}
	return strings.Join(items, ", ")
}
