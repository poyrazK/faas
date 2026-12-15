package state

// adr: 20261101091815 — node-wide measured memory, shared between schedulers.

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"time"
)

// NodeMemoryReport is one compute node's memory as its own scheduler measured
// it (ADR-909): MeasuredMB is the measured admission charge of every instance
// on the node, UsedMB vmmd's summed cgroup memory.current (nil without a fresh
// vmmd report), FrozenInstances the node's frozen VMs, and MeasuredAt when the
// measurement was taken.
//
// VMChargeMB is each VM's charge (MB, vmmd charge_bytes) by instance id, read
// at VMChargeAt, for schedulers admitting sandbox sessions onto the node
// (ADR-20261205174347 §4 amendment 1). It is nil when the node's scheduler
// does not publish them; peers judge its freshness by VMChargeAt alone.
type NodeMemoryReport struct {
	NodeID          string
	MeasuredMB      int
	UsedMB          *int
	FrozenInstances int
	MeasuredAt      time.Time
	VMChargeMB      map[string]float64
	VMChargeAt      time.Time
}

// NodeMemoryReportStore shares node memory between schedulers (ADR
// 20261101091815). Only the scheduler that receives a node's vmmd stream
// writes its row; every scheduler reads them.
type NodeMemoryReportStore interface {
	// UpsertNodeMemoryReport records a node's report unless a newer one is
	// already stored.
	UpsertNodeMemoryReport(ctx context.Context, r NodeMemoryReport) error
	// NodeMemoryReports lists the reports measured after since.
	NodeMemoryReports(ctx context.Context, since time.Time) ([]NodeMemoryReport, error)
}

// UpsertNodeMemoryReport implements NodeMemoryReportStore.
func (s *PgStore) UpsertNodeMemoryReport(ctx context.Context, r NodeMemoryReport) error {
	var charges []byte
	var chargesAt *time.Time
	if r.VMChargeMB != nil {
		b, err := json.Marshal(r.VMChargeMB)
		if err != nil {
			return fmt.Errorf("state: encode node %s VM charges: %w", r.NodeID, err)
		}
		charges, chargesAt = b, &r.VMChargeAt
	}
	if _, err := s.pool.Exec(ctx, `
		insert into node_memory_reports (node_id, measured_mb, used_mb, frozen_instances, measured_at,
		                                 vm_charge_mb, vm_charge_at, reported_at)
		values ($1, $2, $3, $4, $5, $6::jsonb, $7, now())
		on conflict (node_id) do update
		   set measured_mb = excluded.measured_mb, used_mb = excluded.used_mb,
		       frozen_instances = excluded.frozen_instances, measured_at = excluded.measured_at,
		       vm_charge_mb = excluded.vm_charge_mb, vm_charge_at = excluded.vm_charge_at,
		       reported_at = now()
		 where node_memory_reports.measured_at <= excluded.measured_at
	`, r.NodeID, r.MeasuredMB, r.UsedMB, r.FrozenInstances, r.MeasuredAt, charges, chargesAt); err != nil {
		return fmt.Errorf("state: upsert node %s memory report: %w", r.NodeID, err)
	}
	return nil
}

// NodeMemoryReports implements NodeMemoryReportStore.
func (s *PgStore) NodeMemoryReports(ctx context.Context, since time.Time) ([]NodeMemoryReport, error) {
	rows, err := s.pool.Query(ctx, `
		select node_id::text, measured_mb, used_mb, frozen_instances, measured_at, vm_charge_mb, vm_charge_at
		  from node_memory_reports
		 where measured_at > $1`, since)
	if err != nil {
		return nil, fmt.Errorf("state: list node memory reports: %w", err)
	}
	defer rows.Close()
	var out []NodeMemoryReport
	for rows.Next() {
		var r NodeMemoryReport
		var charges []byte
		var chargesAt *time.Time
		if err := rows.Scan(&r.NodeID, &r.MeasuredMB, &r.UsedMB, &r.FrozenInstances, &r.MeasuredAt,
			&charges, &chargesAt); err != nil {
			return nil, fmt.Errorf("state: scan node memory report: %w", err)
		}
		if charges != nil && chargesAt != nil {
			if err := json.Unmarshal(charges, &r.VMChargeMB); err != nil {
				return nil, fmt.Errorf("state: decode node %s VM charges: %w", r.NodeID, err)
			}
			if r.VMChargeMB == nil {
				r.VMChargeMB = map[string]float64{}
			}
			r.VMChargeAt = *chargesAt
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// UpsertNodeMemoryReport mirrors PgStore.UpsertNodeMemoryReport.
func (m *MemStore) UpsertNodeMemoryReport(_ context.Context, r NodeMemoryReport) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.computeNodes[r.NodeID]; !ok {
		return fmt.Errorf("state: upsert node %s memory report: %w", r.NodeID, ErrNotFound)
	}
	if m.nodeMemoryReports == nil {
		m.nodeMemoryReports = map[string]NodeMemoryReport{}
	}
	if old, ok := m.nodeMemoryReports[r.NodeID]; ok && old.MeasuredAt.After(r.MeasuredAt) {
		return nil
	}
	if r.UsedMB != nil {
		used := *r.UsedMB
		r.UsedMB = &used
	}
	r.VMChargeMB = maps.Clone(r.VMChargeMB)
	m.nodeMemoryReports[r.NodeID] = r
	return nil
}

// NodeMemoryReports mirrors PgStore.NodeMemoryReports.
func (m *MemStore) NodeMemoryReports(_ context.Context, since time.Time) ([]NodeMemoryReport, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []NodeMemoryReport
	for _, r := range m.nodeMemoryReports {
		if r.MeasuredAt.After(since) {
			r.VMChargeMB = maps.Clone(r.VMChargeMB)
			out = append(out, r)
		}
	}
	return out, nil
}
