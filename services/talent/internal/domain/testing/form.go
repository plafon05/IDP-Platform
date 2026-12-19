// Package testing validates immutable forms and grades responses without I/O.
package testing

import (
	"errors"
	"slices"
	"strings"
)

var ErrInvalid = errors.New("invalid test form or answer")

type Question struct {
	Prompt       string   `json:"prompt"`
	Kind         string   `json:"kind"`
	Section      string   `json:"section,omitempty"`
	Required     bool     `json:"required"`
	Options      []string `json:"options,omitempty"`
	Correct      []int    `json:"correct,omitempty"`
	Points       int      `json:"points"`
	Competencies []string `json:"competency_ids,omitempty"`
}

type Answer struct {
	Choices []int  `json:"choices,omitempty"`
	Text    string `json:"text,omitempty"`
}

func validText(value string, length int) bool {
	return strings.TrimSpace(value) != "" && len([]rune(value)) <= length && !strings.ContainsRune(value, 0)
}

func choicesValid(choices []int, count int) bool {
	seen := map[int]bool{}
	for _, choice := range choices {
		if choice < 0 || choice >= count || seen[choice] {
			return false
		}
		seen[choice] = true
	}
	return true
}

func Validate(form []Question) error {
	if len(form) < 1 || len(form) > 100 {
		return ErrInvalid
	}
	for _, q := range form {
		if !validText(q.Prompt, 2000) || q.Section != "" && !validText(q.Section, 200) || q.Points < 0 || q.Points > 1000 || len(q.Competencies) > 100 {
			return ErrInvalid
		}
		if q.Kind == "open" {
			if len(q.Options) != 0 || len(q.Correct) != 0 {
				return ErrInvalid
			}
			continue
		}
		switch q.Kind {
		case "single", "scale":
			if len(q.Correct) > 1 {
				return ErrInvalid
			}
		case "multiple":
		default:
			return ErrInvalid
		}
		if len(q.Options) < 2 || len(q.Options) > 30 || !choicesValid(q.Correct, len(q.Options)) ||
			(q.Points > 0) != (len(q.Correct) > 0) {
			return ErrInvalid
		}
		for _, option := range q.Options {
			if !validText(option, 1000) {
				return ErrInvalid
			}
		}
	}
	return nil
}

// Grade returns a nil score for an open response that needs manual review.
func Grade(q Question, a Answer) (*int, error) {
	zero := 0
	if q.Kind == "open" {
		if len(a.Choices) > 0 || a.Text != "" && !validText(a.Text, 10000) || q.Required && a.Text == "" {
			return nil, ErrInvalid
		}
		if a.Text == "" {
			return &zero, nil
		}
		return nil, nil
	}
	if a.Text != "" || !choicesValid(a.Choices, len(q.Options)) || q.Required && len(a.Choices) == 0 ||
		q.Kind != "multiple" && len(a.Choices) > 1 {
		return nil, ErrInvalid
	}
	choices, correct := slices.Clone(a.Choices), slices.Clone(q.Correct)
	slices.Sort(choices)
	slices.Sort(correct)
	if slices.Equal(choices, correct) {
		return &q.Points, nil
	}
	return &zero, nil
}

// ForParticipant returns the form fields shown when taking a test.
func ForParticipant(form []Question) []Question {
	visible := slices.Clone(form)
	for i := range visible {
		visible[i].Correct = nil
		visible[i].Points = 0
		visible[i].Competencies = nil
	}
	return visible
}
