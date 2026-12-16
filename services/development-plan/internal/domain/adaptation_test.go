package domain

import (
	"testing"
	"time"
)

func TestAdaptationUsesLocalHireDayAndIndependentContent(t *testing.T) {
	stageOffset, taskOffset := 2, 1
	tmpl := AdaptationTemplate{Title: "Вводная программа", Stages: []AdaptationStage{{Title: "Начало", DueDays: &stageOffset,
		Tasks: []AdaptationTask{{Title: "Встреча", DueDays: &taskOffset, Weight: 1, Responsible: "employee"}}}}}
	start := time.Date(2027, 3, 27, 22, 30, 0, 0, time.UTC)
	first, err := tmpl.Instantiate(start, "Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	if first.Start != "2027-03-27" || first.End != "2027-03-29" || first.Stages[0].Tasks[0].Deadline != "2027-03-28" {
		t.Fatalf("unexpected dates: %+v", first)
	}
	first.Stages[0].Tasks[0].Title = "Персональное изменение"
	next, err := tmpl.Instantiate(start, "Europe/Berlin")
	if err != nil || next.Stages[0].Tasks[0].Title != "Встреча" {
		t.Fatalf("template changed: %+v %v", next, err)
	}
	tmpl.Stages[0].Tasks[0].Responsible = "manager"
	tmpl.Stages[0].Tasks[0].Review = true
	if _, err = tmpl.Instantiate(start, "Europe/Berlin"); err == nil {
		t.Fatal("manager self-review allowed")
	}
}
