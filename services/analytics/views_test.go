package main

import (
	"testing"
	"time"
)

func TestWeightedCurrentTasksAndDeadlines(t *testing.T) {
	at := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	past := at.Add(-time.Hour)
	future := at.Add(time.Hour)
	summary := newSummary()
	summary.append(signalPayload{Status: "active", Stages: []stage{{Due: &past, Tasks: []task{
		{Weight: 1, Status: "completed", Due: &past}, {Weight: 4, Status: "on_review", Due: &past},
	}}, {Due: &future, Tasks: []task{{Weight: 5, Status: "in_progress", Due: &future}}}}}, at)
	summary.append(signalPayload{Status: "cancelled", Stages: []stage{{Due: &past, Tasks: []task{{Weight: 20, Status: "completed"}}}}}, at)
	summary.finish()
	if summary.Progress == nil || *summary.Progress != 10 || summary.CompletedWeight != 1 || summary.Weight != 10 ||
		summary.OverdueStages != 1 || summary.OverdueTasks != 1 || summary.Plans["cancelled"] != 1 {
		t.Fatalf("unexpected weighted metrics %+v", summary)
	}
	empty := newSummary()
	empty.finish()
	if empty.Progress != nil {
		t.Fatal("empty denominator must be absent")
	}
}

func TestCalendarBounds(t *testing.T) {
	at := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	from, to, err := (filters{From: "2026-12-13", To: "2026-12-15"}).bounds(at)
	if err != nil || from == nil || from.Day() != 13 || to.Day() != 16 || to.Hour() != 0 {
		t.Fatalf("invalid period %v %v %v", from, to, err)
	}
	if _, _, err = (filters{From: "2026-12-18"}).bounds(at); err == nil {
		t.Fatal("accepted future period")
	}
}
