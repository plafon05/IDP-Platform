// Package skillgap compares requirements with the effective final assessment.
package skillgap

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
