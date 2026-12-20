package aitasks

// FallbackReview describes the paths observed in measured assignments. It
// never infers what would have happened if a backup had been unavailable.
type FallbackReview struct {
	Control   FallbackArm `json:"control"`
	Candidate FallbackArm `json:"candidate"`
}

// Each task belongs to exactly one group. Spend is the recorded amount
// across the whole task, including failures and all positions.
type FallbackGroup struct {
	Tasks      int   `json:"tasks"`
	Passed     int   `json:"passed"`
	Unreported int   `json:"unreported"`
	Spend      int64 `json:"recorded_millicents"`
}

type FallbackArm struct {
	Primary        FallbackGroup `json:"primary_only"`
	Fallback       FallbackGroup `json:"with_fallback"`
	Unverified     FallbackGroup `json:"unverified"`
	Incomplete     int           `json:"incomplete_settlements"`
	Calls          int           `json:"logical_calls"`
	FallbackCalls  int           `json:"fallback_calls"`
	BackupSpend    int64         `json:"backup_millicents"`
	PrimaryRetries int64         `json:"primary_retries"`
	BackupRetries  int64         `json:"backup_retries"`
	PrimaryHits    int64         `json:"primary_cache_hits"`
	BackupHits     int64         `json:"backup_cache_hits"`
}

func (r *FallbackReview) arm(candidate bool) *FallbackArm {
	if candidate {
		return &r.Candidate
	}
	return &r.Control
}

func (r *FallbackReview) addTask(t Task, calls, falls, pending int) {
	a := r.arm(t.Candidate)
	a.Calls += calls
	a.FallbackCalls += falls
	incomplete := calls == 0 || t.Calls == 0 || pending > 0 || t.Uncertain
	if incomplete {
		a.Incomplete++
	}
	group := &a.Primary
	switch {
	case falls > 0:
		// A later position proves fallback use even if another call is open.
		group = &a.Fallback
	case incomplete:
		// Missing evidence cannot establish a primary-only path.
		group = &a.Unverified
	}
	group.Tasks++
	group.Spend += t.Cost
	if t.Reported == nil {
		group.Unreported++
	} else if t.Completed && t.Quality {
		group.Passed++
	}
}

// A lease names one target, with zero attempts for a cache hit. Extra
// attempts on the same lease are retries, never another logical call.
func (r *FallbackReview) addTarget(t Served, retries, hits int64) {
	a := r.arm(t.Arm == "candidate")
	if t.Position > 1 {
		a.BackupSpend += t.Spend
		a.BackupRetries += retries
		a.BackupHits += hits
	} else {
		a.PrimaryRetries += retries
		a.PrimaryHits += hits
	}
}
