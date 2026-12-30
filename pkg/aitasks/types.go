// Package aitasks compares app-reported outcomes with settled gateway spend.
// It has no access to prompts, responses, provider keys or traffic controls.
package aitasks

import (
	"crypto/sha256"
	"regexp"
	"time"

	"github.com/google/uuid"
)

const (
	TracePrefix = "g3_"
	MaxTasks    = 5000
	MinSample   = 50
)

var taskType = regexp.MustCompile("^[a-z][a-z0-9_-]{0,47}$")

type Config struct {
	TaskType        string `json:"task_type"`
	Control         string `json:"control_route"`
	Candidate       string `json:"candidate_route"`
	MinCompletion   int    `json:"min_completion_percent"`
	MinQuality      int    `json:"min_quality_percent"`
	MaxP95MS        int64  `json:"max_p95_ms"`
	DeadlineMinutes int    `json:"deadline_minutes"`
}

func ValidID(id string) bool {
	u, err := uuid.Parse(id)
	return err == nil && u != uuid.Nil && u.String() == id
}

func (c Config) Valid() bool {
	return taskType.MatchString(c.TaskType) && ValidID(c.Control) && ValidID(c.Candidate) && c.Control != c.Candidate &&
		c.MinCompletion >= 1 && c.MinCompletion <= 100 && c.MinQuality >= 1 && c.MinQuality <= 100 &&
		c.DeadlineMinutes >= 1 && c.DeadlineMinutes <= 10080 && c.MaxP95MS >= 1 && c.MaxP95MS <= int64(c.DeadlineMinutes)*60000
}

type Study struct {
	Config
	ID            string    `json:"id"`
	Created       time.Time `json:"created_at"`
	RoutesCurrent bool      `json:"routes_current"`
}

type Assignment struct {
	TaskID  string    `json:"task_id"`
	Trace   string    `json:"trace_id"`
	Route   string    `json:"route_id"`
	Arm     string    `json:"arm"`
	Started time.Time `json:"started_at"`
}

// The task UUID is the unit of randomization. A replay of the same logical
// task must return the original trace and arm, including across replicas.
func candidate(study, task string) bool {
	sum := sha256.Sum256([]byte(study + "/" + task))
	return sum[0]&1 == 1
}

type Outcome struct {
	EventID string `json:"event_id"`
	Status  string `json:"status"`
	Quality *bool  `json:"quality_passed,omitempty"`
}

func (o Outcome) Valid() bool {
	return ValidID(o.EventID) && ((o.Status == "completed" && o.Quality != nil) || (o.Status == "failed" && o.Quality == nil))
}

type Task struct {
	Candidate                          bool
	Started                            time.Time
	Reported                           *time.Time
	Completed, Quality                 bool
	Calls, Attempts, FailedCalls, Cost int64
	Uncertain, OffRoute                bool
	// Lost: the spend is uncertain only because a gateway host died during
	// one of the task's calls.
	Lost bool
	// Refused: every call of the task was refused before it reached a
	// provider, so its spend is known to be zero.
	Refused                   bool
	Model, Prompt, Deployment string
}
