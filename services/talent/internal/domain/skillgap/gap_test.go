package skillgap

import "testing"

func TestCalculateUsesOnlyTheFinalLevel(t *testing.T) {
	one, two, three, four := 1, 2, 3, 4
	requirements := []Requirement{{"unassessed", 3}, {"deficit", 3}, {"met", 3}, {"exceeds", 3}}
	report := Calculate(requirements, map[string]Levels{
		"unassessed": {Self: &three, Pending: &four},
		"deficit":    {Self: &one, Pending: &four, Final: &two},
		"met":        {Final: &three},
		"exceeds":    {Final: &four},
	})
	if report[0].Status != "not_assessed" || report[0].Delta != nil || *report[0].Pending != 4 {
		t.Fatalf("unassessed: %+v", report[0])
	}
	for i, expected := range []struct {
		status string
		delta  int
	}{{"deficit", 1}, {"met", 0}, {"met", 0}} {
		row := report[i+1]
		if row.Status != expected.status || row.Delta == nil || *row.Delta != expected.delta {
			t.Fatalf("report row %d: %+v", i+1, row)
		}
	}
}
