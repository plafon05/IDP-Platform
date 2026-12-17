package domain

import (
	"encoding/hex"
	"errors"
	"strings"
	"time"
	_ "time/tzdata"
)

var ErrInput = errors.New("invalid plan content")

type Task struct {
	Reminder        *ReminderPolicy `json:"reminders,omitempty"`
	Responsible     string          `json:"responsible,omitempty"`
	AssignmentError string          `json:"assignment_error,omitempty"`
	DueAt           *time.Time      `json:"due_at"`
	ID              string          `json:"id"`
	Title           string          `json:"title"`
	Instructions    string          `json:"instructions"`
	Deadline        string          `json:"deadline"`
	Weight          int             `json:"weight"`
	Criterion       string          `json:"criterion"`
	Course          *CourseRef      `json:"course,omitempty"`
	EligibleFrom    *time.Time      `json:"eligible_from,omitempty"`
	TestVersion     string          `json:"test_version_id,omitempty"`
	Duration        int             `json:"duration,omitempty"`
	MinimumScore    *int            `json:"minimum_score,omitempty"`
	Competencies    []string        `json:"competency_ids,omitempty"`
	AssignmentID    string          `json:"assignment_id,omitempty"`
	AssignmentState string          `json:"assignment_state,omitempty"`
	Review          bool            `json:"requires_review"`
	Links           []string        `json:"links"`
	Attachments     []string        `json:"attachments"`
	Status          string          `json:"status"`
	ResultScore     *int            `json:"result_score,omitempty"`
	ResultID        string          `json:"result_id,omitempty"`
}
type Stage struct {
	Reminder    *ReminderPolicy `json:"reminders,omitempty"`
	Checkpoints []Checkpoint    `json:"checkpoints,omitempty"`
	DueAt       *time.Time      `json:"due_at"`
	ID          string          `json:"id"`
	Title       string          `json:"title"`
	Deadline    string          `json:"deadline"`
	Tasks       []Task          `json:"tasks"`
}
type Content struct {
	TimeZone      string   `json:"time_zone"`
	Title         string   `json:"title"`
	Goals         string   `json:"goals"`
	CareerGoals   string   `json:"career_goals"`
	ProfileIDs    []string `json:"profile_ids"`
	CompetencyIDs []string `json:"competency_ids"`
	Theme         string   `json:"theme"`
	Start         string   `json:"start_date"`
	End           string   `json:"end_date"`
	Stages        []Stage  `json:"stages"`
}

func date(value string) bool {
	if value == "" {
		return true
	}
	_, err := time.Parse("2006-01-02", value)
	return err == nil
}
func Validate(c Content, instance bool) error {
	if strings.TrimSpace(c.Title) == "" || len([]rune(c.Title)) > 300 || len(c.Goals) > 20000 || len(c.CareerGoals) > 10000 || len(c.Theme) > 300 || len(c.Stages) > 50 {
		return ErrInput
	}
	if !identifiers(c.ProfileIDs) || !identifiers(c.CompetencyIDs) {
		return ErrInput
	}
	if strings.ContainsRune(c.Title+c.Goals+c.CareerGoals+c.Theme, 0) {
		return ErrInput
	}
	if !date(c.Start) || !date(c.End) || instance && (c.Start == "" || c.End == "" || c.Start > c.End) {
		return ErrInput
	}
	count := 0
	for _, stage := range c.Stages {
		if !instance {
			for _, point := range stage.Checkpoints {
				if len(point.Rules) > 0 {
					return ErrInput
				}
			}
		}
		if strings.TrimSpace(stage.Title) == "" || len(stage.Title) > 1000 || !date(stage.Deadline) || !stage.Reminder.Valid() || stage.Reminder != nil && stage.Deadline == "" {
			return ErrInput
		}
		for _, task := range stage.Tasks {
			count++
			if !identifiers(task.Attachments) || len(task.Attachments) > 30 || strings.ContainsRune(task.Title+task.Instructions, 0) {
				return ErrInput
			}
			if count > 500 || strings.TrimSpace(task.Title) == "" || len(task.Title) > 1000 || len(task.Instructions) > 20000 || !date(task.Deadline) || !task.Reminder.Valid() || task.Reminder != nil && task.Deadline == "" || !validCriterion(task) || task.Weight <= 0 || task.Weight > 1e6 {
				return ErrInput
			}
		}
	}
	return nil
}
func Progress(c Content) *float64 {
	var total, completed int64
	for _, stage := range c.Stages {
		for _, task := range stage.Tasks {
			total += int64(task.Weight)
			if task.Status == "completed" {
				completed += int64(task.Weight)
			}
		}
	}
	if total == 0 {
		return nil
	}
	// Floor to hundredths of a percent so an unfinished plan never shows 100%.
	result := float64(completed*10000/total) / 100
	return &result
}

// Prepare preserves accepted results. A changed criterion requires a new task.
func Prepare(c Content, previous *Content, newID func() string) (Content, error) {
	if c.Stages == nil {
		c.Stages = []Stage{}
	}
	old := map[string]Task{}
	oldStages := map[string]bool{}
	if previous != nil {
		for _, s := range previous.Stages {
			oldStages[s.ID] = true
			for _, t := range s.Tasks {
				old[t.ID] = t
			}
		}
	}
	seen := map[string]bool{}
	taskIDs := map[string]string{}
	for si := range c.Stages {
		s := &c.Stages[si]
		if s.Tasks == nil {
			s.Tasks = []Task{}
		}
		if !oldStages[s.ID] {
			s.ID = newID()
		}
		if seen[s.ID] {
			return c, ErrInput
		}
		seen[s.ID] = true
		for ti := range s.Tasks {
			t := &s.Tasks[ti]
			originalID := strings.ToLower(t.ID)
			t.ID = originalID
			t.TestVersion = strings.ToLower(t.TestVersion)
			prior, exists := old[t.ID]
			t.Status = "not_started"
			t.ResultID = ""
			t.ResultScore = nil
			t.EligibleFrom = nil
			t.AssignmentID, t.AssignmentState, t.AssignmentError = "", "", ""
			if exists {
				if prior.ResultID != "" && (!SameCriterion(prior, *t) || prior.Review != t.Review || prior.Responsible != t.Responsible || prior.Title != t.Title || prior.Instructions != t.Instructions) {
					return c, ErrInput
				}
				if SameCriterion(prior, *t) {
					t.Status = prior.Status
					t.ResultID = prior.ResultID
					t.ResultScore = prior.ResultScore
					t.EligibleFrom = prior.EligibleFrom
					t.AssignmentID, t.AssignmentState, t.AssignmentError = prior.AssignmentID, prior.AssignmentState, prior.AssignmentError
				}
			} else {
				t.ID = newID()
			}
			if seen[t.ID] {
				return c, ErrInput
			}
			seen[t.ID] = true
			if originalID != "" {
				if taskIDs[originalID] != "" {
					return c, ErrInput
				}
				taskIDs[originalID] = t.ID
			}
		}
	}
	return prepareCheckpoints(c, previous, newID, taskIDs)
}

func identifiers(ids []string) bool {
	if len(ids) > 200 {
		return false
	}
	seen := map[string]bool{}
	for _, id := range ids {
		canonical := strings.ToLower(id)
		if len(id) != 36 || id[8] != '-' || id[13] != '-' || id[18] != '-' || id[23] != '-' || seen[canonical] {
			return false
		}
		raw, err := hex.DecodeString(strings.ReplaceAll(id, "-", ""))
		if err != nil || len(raw) != 16 {
			return false
		}
		seen[canonical] = true
	}
	return true
}

// ResolveDeadlines freezes the organization's zone and converts a calendar day's
// end to UTC. Draft tasks may omit a deadline; assigned tasks may not.
func ResolveDeadlines(c Content, zone string, assigned bool) (Content, error) {
	if zone == "" {
		zone = "UTC"
	}
	location, err := time.LoadLocation(zone)
	if err != nil {
		return c, ErrInput
	}
	c.TimeZone = zone
	resolve := func(date string, required bool) (*time.Time, error) {
		if date == "" {
			if required {
				return nil, ErrInput
			}
			return nil, nil
		}
		day, err := time.ParseInLocation("2006-01-02", date, location)
		if err != nil {
			return nil, ErrInput
		}
		due := day.AddDate(0, 0, 1).Add(-time.Nanosecond).UTC()
		return &due, nil
	}
	for si := range c.Stages {
		stage := &c.Stages[si]
		stage.DueAt, err = resolve(stage.Deadline, false)
		if err != nil {
			return c, err
		}
		for ti := range stage.Tasks {
			task := &stage.Tasks[ti]
			task.DueAt, err = resolve(task.Deadline, assigned)
			if err != nil {
				return c, err
			}
		}
	}
	return c, nil
}

func validCriterion(task Task) bool {
	if !identifiers(task.Competencies) || task.MinimumScore != nil && (*task.MinimumScore < 0 || *task.MinimumScore > 100000) {
		return false
	}
	switch task.Criterion {
	case "employee_mark":
		return task.TestVersion == "" && task.Duration == 0 && task.MinimumScore == nil && task.Course == nil
	case "lms_result":
		return task.TestVersion == "" && task.Duration == 0 && task.Course.valid()
	case "test_result":
		return task.Course == nil && task.TestVersion != "" && identifiers([]string{task.TestVersion}) && task.Duration >= 1 && task.Duration <= 604800
	default:
		return false
	}
}

func SameCriterion(a, b Task) bool {
	return a.Criterion == b.Criterion && a.TestVersion == b.TestVersion && sameCourse(a.Course, b.Course) && (a.MinimumScore == nil && b.MinimumScore == nil ||
		a.MinimumScore != nil && b.MinimumScore != nil && *a.MinimumScore == *b.MinimumScore)
}
