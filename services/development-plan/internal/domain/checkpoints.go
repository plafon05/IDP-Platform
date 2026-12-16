package domain

import (
	"reflect"
	"strings"
)

type CourseRef struct {
	Source     string `json:"source_id"`
	ID         string `json:"course_id"`
	Assignment string `json:"external_assignment_id,omitempty"`
}

func (c *CourseRef) valid() bool {
	return c != nil && externalID(c.Source) && externalID(c.ID) && (c.Assignment == "" || externalID(c.Assignment))
}

func externalID(value string) bool {
	return value != "" && len(value) <= 200 && strings.TrimSpace(value) == value && !strings.ContainsRune(value, 0)
}

func sameCourse(a, b *CourseRef) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

type Checkpoint struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	TaskIDs []string `json:"task_ids"`
	Reached bool     `json:"reached"`
	Rules   []Rule   `json:"rules,omitempty"`
}

type Rule struct {
	ID           string `json:"id"`
	Competency   string `json:"competency_id"`
	Level        int    `json:"target_level"`
	Mode         string `json:"mode"`
	TestTask     string `json:"test_task_id,omitempty"`
	MinimumScore *int   `json:"minimum_score,omitempty"`
	Actor        string `json:"configured_by,omitempty"`
	Outcome      string `json:"outcome,omitempty"`
}

func prepareCheckpoints(content Content, previous *Content, newID func() string, taskIDs map[string]string) (Content, error) {
	oldPoints := map[string]Checkpoint{}
	if previous != nil {
		for _, stage := range previous.Stages {
			for _, point := range stage.Checkpoints {
				oldPoints[point.ID] = point
			}
		}
	}
	seen := map[string]bool{}
	for i := range content.Stages {
		stage := &content.Stages[i]
		if len(stage.Checkpoints) > 50 {
			return content, ErrInput
		}
		tasks := map[string]Task{}
		for _, task := range stage.Tasks {
			tasks[task.ID] = task
		}
		for j := range stage.Checkpoints {
			point := &stage.Checkpoints[j]
			if strings.TrimSpace(point.Title) == "" || len(point.Title) > 300 || strings.ContainsRune(point.Title, 0) ||
				len(point.TaskIDs) < 1 || !identifiers(point.TaskIDs) || len(point.Rules) > 20 {
				return content, ErrInput
			}
			point.ID = strings.ToLower(point.ID)
			old, exists := oldPoints[point.ID]
			for k, id := range point.TaskIDs {
				point.TaskIDs[k] = taskIDs[strings.ToLower(id)]
				if _, ok := tasks[point.TaskIDs[k]]; !ok {
					return content, ErrInput
				}
			}
			point.Reached = false
			if exists && reflect.DeepEqual(old.TaskIDs, point.TaskIDs) {
				point.Reached = old.Reached
			} else {
				point.ID = newID()
				old = Checkpoint{}
			}
			if seen[point.ID] {
				return content, ErrInput
			}
			seen[point.ID] = true
			oldRules := map[string]Rule{}
			for _, rule := range old.Rules {
				oldRules[rule.ID] = rule
			}
			competence := map[string]bool{}
			for k := range point.Rules {
				rule := &point.Rules[k]
				rule.ID = strings.ToLower(rule.ID)
				rule.Competency = strings.ToLower(rule.Competency)
				if !identifiers([]string{rule.Competency}) || rule.Level < 1 || rule.Level > 20 ||
					rule.Mode != "final" && rule.Mode != "pending" || competence[rule.Competency] {
					return content, ErrInput
				}
				competence[rule.Competency] = true
				if rule.TestTask != "" {
					rule.TestTask = taskIDs[strings.ToLower(rule.TestTask)]
					if tasks[rule.TestTask].Criterion != "test_result" || rule.MinimumScore == nil ||
						*rule.MinimumScore < 0 || *rule.MinimumScore > 100000 {
						return content, ErrInput
					}
				} else if rule.MinimumScore != nil {
					return content, ErrInput
				}
				prior := oldRules[rule.ID]
				rule.Actor, rule.Outcome = prior.Actor, prior.Outcome
				if !reflect.DeepEqual(prior, *rule) {
					rule.ID, rule.Actor, rule.Outcome = newID(), "", ""
				}
				if seen[rule.ID] {
					return content, ErrInput
				}
				seen[rule.ID] = true
			}
		}
	}
	return content, nil
}
