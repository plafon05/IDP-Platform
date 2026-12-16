package domain

import "time"

type AdaptationTemplate struct {
	Title  string            `json:"title"`
	Stages []AdaptationStage `json:"stages"`
}
type AdaptationStage struct {
	Title   string           `json:"title"`
	DueDays *int             `json:"due_days"`
	Tasks   []AdaptationTask `json:"tasks"`
}
type AdaptationTask struct {
	Title        string   `json:"title"`
	Instructions string   `json:"instructions"`
	DueDays      *int     `json:"due_days"`
	Responsible  string   `json:"responsible"`
	Review       bool     `json:"requires_review"`
	Weight       int      `json:"weight"`
	Links        []string `json:"links"`
}

func (template AdaptationTemplate) Instantiate(start time.Time, zone string) (Content, error) {
	if zone == "" {
		zone = "UTC"
	}
	location, err := time.LoadLocation(zone)
	if err != nil {
		return Content{}, ErrInput
	}
	day := start.In(location)
	content := Content{Title: template.Title, Start: day.Format(time.DateOnly), End: day.Format(time.DateOnly)}
	if len(template.Stages) == 0 {
		return content, ErrInput
	}
	deadline := func(offset *int) (string, error) {
		if offset == nil || *offset < 0 || *offset > 3650 {
			return "", ErrInput
		}
		due := day.AddDate(0, 0, *offset).Format(time.DateOnly)
		if due > content.End {
			content.End = due
		}
		return due, nil
	}
	for _, source := range template.Stages {
		due, err := deadline(source.DueDays)
		if err != nil || len(source.Tasks) == 0 {
			return content, ErrInput
		}
		stage := Stage{Title: source.Title, Deadline: due}
		for _, sourceTask := range source.Tasks {
			due, err := deadline(sourceTask.DueDays)
			if err != nil || due > stage.Deadline {
				return content, ErrInput
			}
			stage.Tasks = append(stage.Tasks, Task{Title: sourceTask.Title, Instructions: sourceTask.Instructions, Deadline: due,
				Weight: sourceTask.Weight, Criterion: "employee_mark", Responsible: sourceTask.Responsible, Review: sourceTask.Review, Links: sourceTask.Links})
		}
		content.Stages = append(content.Stages, stage)
	}
	if err = ValidateAdaptation(content); err != nil {
		return content, err
	}
	return ResolveDeadlines(content, zone, true)
}

func ValidateAdaptation(content Content) error {
	if err := Validate(content, true); err != nil {
		return err
	}
	for _, stage := range content.Stages {
		if len(stage.Checkpoints) != 0 {
			return ErrInput
		}
		for _, task := range stage.Tasks {
			if task.Criterion != "employee_mark" || task.Responsible != "employee" && task.Responsible != "manager" || task.Responsible == "manager" && task.Review {
				return ErrInput
			}
		}
	}
	return nil
}
