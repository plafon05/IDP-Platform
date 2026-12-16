package domain

import "testing"

func TestCompletionUsesTrustedCriterionAndReview(t *testing.T) {
	five, six := 5, 6
	for _, item := range []struct {
		task   Task
		result TaskResult
		want   string
	}{
		{Task{Criterion: "employee_mark"}, TaskResult{Source: "employee_mark", Completed: true}, "completed"},
		{Task{Criterion: "test_result"}, TaskResult{Source: "employee_mark", Completed: true}, "in_progress"},
		{Task{Criterion: "test_result", MinimumScore: &six}, TaskResult{Source: "test_result", Completed: true, Score: &five}, "in_progress"},
		{Task{Criterion: "test_result", MinimumScore: &six}, TaskResult{Source: "test_result", Completed: true}, "in_progress"},
		{Task{Criterion: "test_result"}, TaskResult{Source: "test_result", Completed: true}, "completed"},
		{Task{Criterion: "lms_result", Review: true}, TaskResult{Source: "lms_result", Completed: true}, "on_review"},
		{Task{Criterion: "lms_result"}, TaskResult{Source: "lms_result", Completed: false, Score: &six}, "in_progress"},
	} {
		if got := Completion(item.task, item.result); got != item.want {
			t.Errorf("%+v %+v: got %s, want %s", item.task, item.result, got, item.want)
		}
	}
}
