package gregalemanifest

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
)

// agentsOnlyFields are the sections an agents_only manifest may use. Buckets
// stay because an agent can deliver its results to one.
var agentsOnlyFields = map[string]bool{
	"SchemaVersion": true, "Agents": true, "AgentsOnly": true, "Teams": true, "Buckets": true,
	"Labels": true, "Project": true,
}

// validateAgentsOnly refuses every section that needs the app's own process
// or URL, so a source cannot declare something that would never run. Naming
// what is allowed keeps a section added later refused until it is considered.
func (m *Manifest) validateAgentsOnly() error {
	if !m.AgentsOnly {
		return nil
	}
	if len(m.Agents) == 0 {
		return errors.New("agents_only: declare at least one agent in agents")
	}
	for _, a := range m.Agents {
		for _, c := range a.OutcomeChecks {
			if c.SQL != nil || c.HTTP != nil {
				return errAgentsOnlyCheck
			}
		}
	}
	v := reflect.ValueOf(m).Elem()
	for i := range v.NumField() {
		field := v.Type().Field(i)
		if agentsOnlyFields[field.Name] || unset(v.Field(i)) {
			continue
		}
		name, _, _ := strings.Cut(field.Tag.Get("yaml"), ",")
		if name == "" || name == "-" {
			name = field.Name
		}
		return fmt.Errorf("agents_only: %s needs an app to run; remove it, or remove agents_only", name)
	}
	return nil
}

func unset(v reflect.Value) bool {
	if v.Kind() == reflect.Slice || v.Kind() == reflect.Map {
		return v.Len() == 0
	}
	return v.IsZero()
}
