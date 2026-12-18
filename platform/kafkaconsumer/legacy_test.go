package kafkaconsumer

import "testing"

func TestNormalizeEmployeeCorrelation(t *testing.T) {
	compact := "4c72c82179c84130b245616fb40d6bea"
	canonical := "4c72c821-79c8-4130-b245-616fb40d6bea"
	for _, tc := range []struct{ topic, value, want string }{
		{"employee.events.v1", compact, canonical},
		{"employee.events.v1", canonical, canonical},
		{"employee.events.v1", compact[:31] + "z", compact[:31] + "z"},
		{"talent.events.v1", compact, compact},
	} {
		if got := NormalizeEmployeeCorrelation(tc.topic, tc.value); got != tc.want {
			t.Errorf("NormalizeEmployeeCorrelation(%q, %q) = %q, want %q", tc.topic, tc.value, got, tc.want)
		}
	}
}
