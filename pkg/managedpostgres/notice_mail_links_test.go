package managedpostgres

import (
	"testing"
	"time"
)

// A direct send links each notice once; the plan excess reminder links only
// after the first email, and only for the date that email named
// (ADR-20261025094915 amendment 2026-12-15).
func TestMemoryNoticeMailLinks(t *testing.T) {
	ctx := t.Context()
	s := NewMemoryStore()
	period := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	event := CapEvent{SubjectID: "subject-1", PeriodStart: period, Threshold: CapThresholdWarning, ReachedAt: period.Add(time.Hour),
		Used: 80, Allowance: 100, Ceiling: 100}
	if linked, err := s.LinkCapEventMail(ctx, event, "m1"); err != nil || linked {
		t.Fatalf("unrecorded event linked = %v, %v", linked, err)
	}
	if _, err := s.RecordCapEvent(ctx, event); err != nil {
		t.Fatal(err)
	}
	for i, want := range []bool{true, false} {
		if linked, err := s.LinkCapEventMail(ctx, event, "m1"); err != nil || linked != want {
			t.Fatalf("cap link %d = %v, %v; want %v", i, linked, err, want)
		}
	}
	if got, err := s.MostSevereCapEvent(ctx, "subject-1", period); err != nil || got == nil || !got.Mailed {
		t.Fatalf("linked event reads %+v, %v; want mailed", got, err)
	}

	deleteAt := period.AddDate(0, 1, 0)
	s.planExcessNotices["db-1"] = memoryPlanExcessNotice{PlanExcessNotice: PlanExcessNotice{DatabaseID: "db-1", RecordedAt: period}}
	if linked, _ := s.LinkPlanExcessReminderMail(ctx, "db-1", deleteAt, "r1"); linked {
		t.Fatal("reminder linked before the first email")
	}
	if linked, err := s.LinkPlanExcessNoticeMail(ctx, "db-1", deleteAt, "p1"); err != nil || !linked {
		t.Fatalf("plan excess link = %v, %v", linked, err)
	}
	if n := s.planExcessNotices["db-1"]; !n.mailed || !n.deleteAt.Equal(deleteAt) {
		t.Fatalf("notice after link = %+v; want mailed with the named date", n)
	}
	if linked, _ := s.LinkPlanExcessNoticeMail(ctx, "db-1", deleteAt.Add(time.Hour), "p2"); linked {
		t.Fatal("a second first-email link moved the deletion date")
	}
	if linked, _ := s.LinkPlanExcessReminderMail(ctx, "db-1", deleteAt.Add(time.Hour), "r1"); linked {
		t.Fatal("reminder linked for a date the first email did not name")
	}
	for i, want := range []bool{true, false} {
		if linked, err := s.LinkPlanExcessReminderMail(ctx, "db-1", deleteAt, "r1"); err != nil || linked != want {
			t.Fatalf("reminder link %d = %v, %v; want %v", i, linked, err, want)
		}
	}
}
