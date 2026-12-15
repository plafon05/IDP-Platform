package domain

import (
	"fmt"
	"testing"
)

func fixture() Content {
	return Content{Title: "План", Start: "2026-12-14", End: "2027-01-14", Stages: []Stage{{ID: "s", Title: "Этап", Tasks: []Task{
		{ID: "a", Title: "A", Weight: 1, Criterion: "employee_mark", Status: "completed", ResultID: "result"},
		{ID: "b", Title: "B", Weight: 3, Criterion: "employee_mark", Review: true, Status: "on_review"},
	}}}}
}
func TestWeightedProgress(t *testing.T) {
	c := fixture()
	if p := Progress(c); p == nil || *p != 25 {
		t.Fatal("expected 25 percent")
	}
	c.Stages[0].Tasks[0].Weight = 1000000
	c.Stages[0].Tasks[1].Weight = 1
	if p := Progress(c); p == nil || *p != 99.99 {
		t.Fatal("unfinished plan must stay below 100 percent")
	}
	c.Stages[0].Tasks = nil
	if Progress(c) != nil {
		t.Fatal("empty denominator must be null")
	}
}
func TestPreparePreservesHistory(t *testing.T) {
	old := fixture()
	next := fixture()
	next.Stages[0].Tasks[0].Weight = 2
	id := 0
	fresh := func() string { id++; return fmt.Sprint(id) }
	result, err := Prepare(next, &old, fresh)
	if err != nil {
		t.Fatal(err)
	}
	if result.Stages[0].Tasks[0].ResultID != "result" {
		t.Fatal("result lost")
	}
	clone, err := Prepare(fixture(), nil, fresh)
	if err != nil {
		t.Fatal(err)
	}
	if clone.Stages[0].Tasks[0].ID == "a" || clone.Stages[0].Tasks[0].ResultID != "" || clone.Stages[0].Tasks[0].Status != "not_started" {
		t.Fatal("instance shares state")
	}
	changed := fixture()
	changed.Stages[0].Tasks[0].Review = true
	if _, err = Prepare(changed, &old, fresh); err == nil {
		t.Fatal("completed criterion overwritten")
	}
}
func TestValidate(t *testing.T) {
	c := fixture()
	c.Stages[0].Tasks[0].Weight = 0
	if Validate(c, true) == nil {
		t.Fatal("zero weight accepted")
	}
	c = fixture()
	c.Stages[0].Tasks[0].Criterion = "test"
	if Validate(c, true) == nil {
		t.Fatal("unimplemented criterion accepted")
	}
}

func TestCalendarDeadlineAndRequiredAssignment(t *testing.T) {
	c := fixture()
	if _, err := ResolveDeadlines(c, "UTC", true); err == nil {
		t.Fatal("assigned task without deadline")
	}
	for i := range c.Stages[0].Tasks {
		c.Stages[0].Tasks[i].Deadline = "2027-03-28"
	}
	resolved, err := ResolveDeadlines(c, "Europe/Berlin", true)
	if err != nil {
		t.Fatal(err)
	}
	if got := resolved.Stages[0].Tasks[0].DueAt.Format("2006-01-02T15:04:05.999999999Z07:00"); got != "2027-03-28T21:59:59.999999999Z" {
		t.Fatalf("DST day end: %s", got)
	}
}
