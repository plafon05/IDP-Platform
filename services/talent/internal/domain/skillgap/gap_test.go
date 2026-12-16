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

func TestRecommendDeduplicatesCompetenciesAndOrdersSources(t *testing.T) {
	a, b := 2, 3
	gaps := []Row{
		{Requirement: Requirement{CompetencyID: "one"}, Status: "deficit", Delta: &a},
		{Requirement: Requirement{CompetencyID: "one"}, Status: "deficit", Delta: &b},
		{Requirement: Requirement{CompetencyID: "missing"}, Status: "not_assessed"},
	}
	candidates := []DevelopmentCandidate{
		{ID: "task", Kind: "task", Competencies: []string{"one", "one"}},
		{ID: "course", Kind: "lms_course", Competencies: []string{"one"}},
		{ID: "missing", Kind: "plan", Competencies: []string{"missing"}},
	}
	result := Recommend(gaps, candidates, 2)
	if len(result.Items) != 2 || result.Items[0].Kind != "lms_course" || result.Items[1].Score != 3 ||
		len(result.AssessFirst) != 1 || result.AssessFirst[0] != "missing" {
		t.Fatalf("unexpected recommendations: %+v", result)
	}
}
