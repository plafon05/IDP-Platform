package domain

import (
	"testing"
	"time"
)

func TestScheduleTaskAndStageWithVersionsOfDeadlines(t *testing.T) {
	deadline := time.Date(2027, 3, 28, 21, 59, 59, 123456789, time.UTC)
	reminder := &ReminderPolicy{BeforeHours: []int{24, 1}, Overdue: true}
	task := Task{ID: "task", Deadline: "2027-03-28", DueAt: &deadline, Reminder: reminder, Status: "not_started"}
	plan := Content{Stages: []Stage{{ID: "stage", DueAt: &deadline, Reminder: reminder, Tasks: []Task{task}}}}
	entries := Reminders(plan)
	if len(entries) != 6 {
		t.Fatalf("expected six schedules, got %d", len(entries))
	}
	if entries[0].Type != "task" || entries[3].Type != "stage" || !entries[0].Fire.Equal(deadline.Truncate(time.Microsecond).Add(-24*time.Hour)) {
		t.Fatal("wrong reminder timestamp or kind")
	}
	moved := deadline.AddDate(0, 0, 1)
	plan.Stages[0].Tasks[0].DueAt = &moved
	if after := Reminders(plan); !after[0].Deadline.Equal(moved.Truncate(time.Microsecond)) || after[0].Fire.Equal(entries[0].Fire) {
		t.Fatal("task reschedule did not change the schedule")
	}
	plan.Stages[0].Tasks[0].Status = "completed"
	if len(Reminders(plan)) != 0 {
		t.Fatal("future reminders for a fully complete stage")
	}
	if (&ReminderPolicy{BeforeHours: []int{1, 1}}).Valid() {
		t.Fatal("duplicate reminder lead time accepted")
	}
}
