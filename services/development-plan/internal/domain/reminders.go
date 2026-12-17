package domain

import "time"

type ReminderPolicy struct {
	BeforeHours []int `json:"before_hours"`
	Overdue     bool  `json:"overdue"`
}

func (p *ReminderPolicy) Valid() bool {
	if p == nil {
		return true
	}
	if len(p.BeforeHours) > 10 {
		return false
	}
	seen := map[int]bool{}
	for _, hours := range p.BeforeHours {
		if hours < 1 || hours > 720 || seen[hours] {
			return false
		}
		seen[hours] = true
	}
	return true
}

type Reminder struct {
	Object   string
	Type     string
	Kind     string
	Deadline time.Time
	Fire     time.Time
}

func Reminders(content Content) []Reminder {
	var result []Reminder
	schedule := func(id, kind string, deadline *time.Time, policy *ReminderPolicy) {
		if deadline == nil || policy == nil {
			return
		}
		due := deadline.UTC().Truncate(time.Microsecond)
		for _, hours := range policy.BeforeHours {
			result = append(result, Reminder{Object: id, Type: kind, Kind: "due", Deadline: due, Fire: due.Add(-time.Duration(hours) * time.Hour)})
		}
		if policy.Overdue {
			result = append(result, Reminder{Object: id, Type: kind, Kind: "overdue", Deadline: due, Fire: due})
		}
	}
	for _, stage := range content.Stages {
		complete := len(stage.Tasks) > 0
		for _, task := range stage.Tasks {
			if task.Status != "completed" {
				complete = false
				schedule(task.ID, "task", task.DueAt, task.Reminder)
			}
		}
		if !complete {
			schedule(stage.ID, "stage", stage.DueAt, stage.Reminder)
		}
	}
	return result
}
