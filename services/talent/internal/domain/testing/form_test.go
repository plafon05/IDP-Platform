package testing

import "testing"

func TestGrade(t *testing.T) {
	question := Question{Prompt: "Select two", Kind: "multiple", Options: []string{"A", "B", "C"}, Correct: []int{0, 2}, Points: 5, Required: true}
	if err := Validate([]Question{question}); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name    string
		choices []int
		points  int
		invalid bool
	}{
		{"order independent", []int{2, 0}, 5, false}, {"partial selection", []int{0}, 0, false},
		{"duplicate", []int{0, 0}, 0, true}, {"missing", nil, 0, true}, {"invalid option", []int{9}, 0, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			score, err := Grade(question, Answer{Choices: test.choices})
			if (err != nil) != test.invalid || err == nil && (score == nil || *score != test.points) {
				t.Fatalf("score=%v error=%v", score, err)
			}
		})
	}
	open := Question{Prompt: "Explain", Kind: "open", Points: 4, Required: true}
	if points, err := Grade(open, Answer{Text: "Context"}); err != nil || points != nil {
		t.Fatal("open answer must await manual review")
	}
	if _, err := Grade(open, Answer{}); err == nil {
		t.Fatal("required answer accepted empty")
	}
}
