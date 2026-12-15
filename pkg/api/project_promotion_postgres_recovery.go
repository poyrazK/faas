package api

import "time"

// ProjectPromotionPostgresRecovery describes recorded recovery evidence for
// the target environment's bound databases.
type ProjectPromotionPostgresRecovery struct {
	Environment         string                             `json:"environment"`
	EvaluatedAt         time.Time                          `json:"evaluated_at"`
	MaxAgeSeconds       float64                            `json:"max_age_seconds"`
	BackupMaxAgeSeconds float64                            `json:"backup_max_age_seconds,omitempty"`
	Status              string                             `json:"status"`
	Code                string                             `json:"code"`
	Databases           []ProjectPromotionRecoveryDatabase `json:"databases"`
}

type ProjectPromotionRecoveryDatabase struct {
	DatabaseID     string                            `json:"database_id"`
	Name           string                            `json:"name"`
	Status         string                            `json:"status"`
	Code           string                            `json:"code"`
	NeedsAttention bool                              `json:"needs_attention"`
	LatestRunID    string                            `json:"latest_run_id,omitempty"`
	LastPassingAt  *time.Time                        `json:"last_passing_at,omitempty"`
	Action         *ManagedPostgresRecoveryAction    `json:"action,omitempty"`
	Bindings       []ProjectPromotionRecoveryBinding `json:"bindings"`
	BackupCheck    *ManagedPostgresBackupCheck       `json:"backup_check,omitempty"`
}

type ProjectPromotionRecoveryBinding struct {
	WorkloadSlug   string `json:"workload_slug"`
	AppID          string `json:"app_id"`
	BindingID      string `json:"binding_id"`
	EnvironmentKey string `json:"environment_key"`
	State          string `json:"state"`
}
