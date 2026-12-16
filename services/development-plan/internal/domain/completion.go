package domain

type TaskResult struct {
	Source    string
	Completed bool
	Score     *int
}

type CompletionStrategy func(Task, TaskResult) bool

func EmployeeMarkStrategy(_ Task, result TaskResult) bool {
	return result.Source == "employee_mark" && result.Completed
}

func LMSCourseStrategy(task Task, result TaskResult) bool {
	return result.Source == "lms_result" && result.Completed && meetsThreshold(task, result)
}

func TestResultStrategy(task Task, result TaskResult) bool {
	return result.Source == "test_result" && result.Completed && meetsThreshold(task, result)
}

func meetsThreshold(task Task, result TaskResult) bool {
	return task.MinimumScore == nil || result.Score != nil && *result.Score >= *task.MinimumScore
}

func Completion(task Task, result TaskResult) string {
	var strategy CompletionStrategy
	switch task.Criterion {
	case "employee_mark":
		strategy = EmployeeMarkStrategy
	case "lms_result":
		strategy = LMSCourseStrategy
	case "test_result":
		strategy = TestResultStrategy
	default:
		return "in_progress"
	}
	if !strategy(task, result) {
		return "in_progress"
	}
	if task.Review {
		return "on_review"
	}
	return "completed"
}
