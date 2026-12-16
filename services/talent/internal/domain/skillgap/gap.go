// Package skillgap compares requirements with the effective final assessment.
package skillgap

import "sort"

type Requirement struct {
	CompetencyID string `json:"competency_id"`
	Level        int    `json:"level"`
}

type Levels struct {
	Self      *int    `json:"self"`
	Pending   *int    `json:"pending"`
	Final     *int    `json:"final"`
	PendingID *string `json:"pending_id"`
}

type Row struct {
	Requirement
	Levels
	Status string `json:"status"`
	Delta  *int   `json:"delta"`
}

func Calculate(requirements []Requirement, levels map[string]Levels) []Row {
	result := make([]Row, 0, len(requirements))
	for _, requirement := range requirements {
		row := Row{Requirement: requirement, Levels: levels[requirement.CompetencyID], Status: "not_assessed"}
		if row.Final != nil {
			delta := max(0, requirement.Level-*row.Final)
			row.Delta = &delta
			row.Status = "met"
			if delta > 0 {
				row.Status = "deficit"
			}
		}
		result = append(result, row)
	}
	return result
}

type DevelopmentCandidate struct {
	ID            string   `json:"id"`
	Kind          string   `json:"kind"`
	Title         string   `json:"title"`
	Competencies  []string `json:"competency_ids"`
	SourceVersion int64    `json:"source_version"`
	SourceID      string   `json:"source_id,omitempty"`
	URL           string   `json:"url,omitempty"`
}
type Recommendation struct {
	DevelopmentCandidate
	Score int `json:"score"`
}
type Recommendations struct {
	Items       []Recommendation `json:"items"`
	AssessFirst []string         `json:"assess_first"`
}

// Recommend uses the largest deficit per competency across the selected profiles.
func Recommend(gaps []Row, candidates []DevelopmentCandidate, limit int) Recommendations {
	result := Recommendations{Items: []Recommendation{}, AssessFirst: []string{}}
	deficits := map[string]int{}
	missing := map[string]bool{}
	for _, gap := range gaps {
		if gap.Status == "not_assessed" {
			missing[gap.CompetencyID] = true
		}
		if gap.Status == "deficit" && gap.Delta != nil {
			deficits[gap.CompetencyID] = max(deficits[gap.CompetencyID], *gap.Delta)
		}
	}
	for id := range missing {
		result.AssessFirst = append(result.AssessFirst, id)
	}
	sort.Strings(result.AssessFirst)
	for _, candidate := range candidates {
		seen := map[string]bool{}
		score := 0
		for _, id := range candidate.Competencies {
			if !seen[id] {
				score += deficits[id]
				seen[id] = true
			}
		}
		if score > 0 {
			result.Items = append(result.Items, Recommendation{candidate, score})
		}
	}
	sort.Slice(result.Items, func(i, j int) bool {
		a, b := result.Items[i], result.Items[j]
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.ID != b.ID {
			return a.ID < b.ID
		}
		return a.SourceID < b.SourceID
	})
	result.Items = result.Items[:min(len(result.Items), max(0, limit))]
	return result
}
