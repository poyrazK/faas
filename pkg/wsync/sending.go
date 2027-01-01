package wsync

// Sending is what a sync is about to push, kept in its record before the push
// starts. A push whose answer is lost (a dropped connection, a killed command,
// a full disk) may still have been applied; without this the next sync would
// take the sync's own files for changes made in the sandbox.
type Sending struct {
	Puts    []Entry  `json:"puts,omitempty"`
	Deletes []string `json:"deletes,omitempty"`
}

// Sending is the plan's push of files, or nil when it has none.
func (plan SyncPlan) Sending() *Sending {
	if len(plan.Push) == 0 {
		return nil
	}
	s := &Sending{}
	for _, op := range plan.Push {
		if op.Kind == OpPut {
			s.Puts = append(s.Puts, op.Entry)
		} else {
			s.Deletes = append(s.Deletes, op.Path)
		}
	}
	return s
}

// Landed puts into base what the sandbox holds of s: both sides agreed on it,
// whatever was edited since. What did not arrive, or changed there afterwards,
// keeps its old base.
func (s *Sending) Landed(base, remote Index) {
	if s == nil {
		return
	}
	for _, e := range s.Puts {
		if r := remote.get(e.Path); r != nil && r.Version() == e.Version() {
			base[e.Path] = e
		}
	}
	for _, p := range s.Deletes {
		if remote.get(p) == nil {
			delete(base, p)
		}
	}
}
