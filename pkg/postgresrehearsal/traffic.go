package postgresrehearsal

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	pgq "github.com/pganalyze/pg_query_go/v6"
	pgquery "github.com/wasilibs/go-pgquery"
)

const (
	MaxTrafficConfigBytes      = 16 << 10
	InvalidTrafficWorkloadCode = "invalid_migration_traffic_workload"
	TrafficStatementTimeoutMS  = 1200
)

// TrafficWorkload contains statements from the trusted base revision. It is
// consumed with the rehearsal plan and is never part of retained evidence.
type TrafficWorkload struct {
	ReadSQL   string                 `json:"read_sql"`
	WriteSQL  string                 `json:"write_sql"`
	Budget    *TrafficBudgetLimits   `json:"budget,omitempty"`
	Coverage  string                 `json:"coverage,omitempty"`
	Workloads []NamedTrafficWorkload `json:"workloads,omitempty"`
}

type NamedTrafficWorkload struct {
	Name     string               `json:"name"`
	ReadSQL  string               `json:"read_sql"`
	WriteSQL string               `json:"write_sql"`
	Budget   *TrafficBudgetLimits `json:"budget,omitempty"`
}

// ParseTrafficWorkload validates the same JSON for setup and hosted rehearsals.
func ParseTrafficWorkload(data []byte) (TrafficWorkload, error) {
	var workload TrafficWorkload
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if len(data) > MaxTrafficConfigBytes || decoder.Decode(&workload) != nil ||
		!errors.Is(decoder.Decode(new(any)), io.EOF) || workload.Budget != nil && !workload.Budget.valid() ||
		workload.Coverage != "" && workload.Coverage != api.PostgresMigrationTrafficAllFlagged {
		return TrafficWorkload{}, ErrPRSourceInvalid
	}
	if workload.Workloads == nil {
		if !validTrafficStatements(workload.ReadSQL, workload.WriteSQL) {
			return TrafficWorkload{}, ErrPRSourceInvalid
		}
		return workload, nil
	}
	if workload.ReadSQL != "" || workload.WriteSQL != "" || workload.Budget != nil ||
		len(workload.Workloads) == 0 || len(workload.Workloads) > api.MaxPostgresMigrationTrafficWorkloads {
		return TrafficWorkload{}, ErrPRSourceInvalid
	}
	seen := make(map[string]bool, len(workload.Workloads))
	for _, item := range workload.Workloads {
		if !api.ValidPostgresMigrationWorkloadName(item.Name) || seen[item.Name] ||
			item.Budget != nil && !item.Budget.valid() || !validTrafficStatements(item.ReadSQL, item.WriteSQL) {
			return TrafficWorkload{}, ErrPRSourceInvalid
		}
		seen[item.Name] = true
	}
	return workload, nil
}

func validTrafficStatements(readSQL, writeSQL string) bool {
	read := trafficStatement(readSQL).GetSelectStmt()
	write := trafficStatement(writeSQL)
	return read != nil && read.GetIntoClause() == nil && len(read.GetLockingClause()) == 0 &&
		(write.GetInsertStmt() != nil || write.GetUpdateStmt() != nil || write.GetDeleteStmt() != nil)
}

// TrafficBudgetLimits caps elapsed time added by the migration over the
// corresponding baseline. Nil fields leave that operation uncapped.
type TrafficBudgetLimits struct {
	MaxReadExtraMS  *int64 `json:"max_read_extra_ms,omitempty"`
	MaxWriteExtraMS *int64 `json:"max_write_extra_ms,omitempty"`
}

func (b TrafficBudgetLimits) valid() bool {
	for _, limit := range []*int64{b.MaxReadExtraMS, b.MaxWriteExtraMS} {
		if limit != nil && (*limit < 0 || *limit > TrafficStatementTimeoutMS) {
			return false
		}
	}
	return true
}

// EvaluateTrafficBudget requires both before-and-during pairs on one migration
// file. A legacy measurement can prove a lock timeout, but only measurements
// with retained policy provenance can satisfy the budget.
func EvaluateTrafficBudget(traffic api.PostgresMigrationTraffic, limits *TrafficBudgetLimits) api.PostgresMigrationTrafficBudget {
	decision := api.DescribePostgresMigrationTrafficBudget
	if traffic.Outcome != api.PostgresMigrationTrafficMeasured || traffic.Baseline == nil || traffic.During == nil {
		return decision(api.PostgresMigrationTrafficSamplesMissing)
	}
	if !api.ValidPostgresMigrationLockRiskPath(traffic.Path) || traffic.LockBudgetMS != api.PostgresMigrationTrafficLockBudgetMS {
		return decision(api.PostgresMigrationTrafficSamplesIncomplete)
	}
	samples := []struct {
		operation      string
		before, during *api.PostgresMigrationTrafficSample
	}{
		{"read", traffic.Baseline.Read, traffic.During.Read},
		{"write", traffic.Baseline.Write, traffic.During.Write},
	}
	for _, s := range samples {
		if s.before == nil || s.during == nil || s.before.Status != "completed" ||
			s.before.DurationMS < 0 || s.during.DurationMS < 0 {
			return decision(api.PostgresMigrationTrafficSamplesIncomplete)
		}
	}
	for _, s := range samples {
		if s.during.Status == "lock_timeout" && s.during.LockWaitObserved && s.during.BlockedByMigration {
			result := decision(api.PostgresMigrationTrafficLockTimeout)
			budget := int64(traffic.LockBudgetMS)
			result.Path, result.Operation, result.LimitMS = traffic.Path, s.operation, &budget
			return result
		}
	}
	for _, s := range samples {
		if s.during.Status != "completed" {
			return decision(api.PostgresMigrationTrafficSamplesIncomplete)
		}
	}
	if limits == nil || !limits.valid() {
		return decision(api.PostgresMigrationTrafficBudgetUnavailable)
	}
	for i, limit := range []*int64{limits.MaxReadExtraMS, limits.MaxWriteExtraMS} {
		sample := samples[i]
		if extra := sample.during.DurationMS - sample.before.DurationMS; limit != nil && extra > *limit {
			result := decision(api.PostgresMigrationTrafficLatencyExceeded)
			result.Path, result.Operation, result.LimitMS, result.ObservedMS = traffic.Path, sample.operation, limit, &extra
			return result
		}
	}
	return decision(api.PostgresMigrationTrafficBudgetPassed)
}

func trafficStatement(sql string) *pgq.Node {
	if strings.ContainsRune(sql, '\x00') {
		return nil
	}
	tree, err := pgquery.Parse(sql)
	if err != nil || len(tree.GetStmts()) != 1 {
		return nil
	}
	return tree.GetStmts()[0].GetStmt()
}
