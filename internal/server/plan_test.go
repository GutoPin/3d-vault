package server

import "testing"

func TestParseHours(t *testing.T) {
	for in, want := range map[string]int64{"": 0, "8": 480, "1,5": 90, " 2.25 ": 135} {
		if got, err := parseHours(in); err != nil || got != want {
			t.Errorf("parseHours(%q) = %d, %v; quiero %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"-1", "ocho", "NaN"} {
		if _, err := parseHours(bad); err == nil {
			t.Errorf("parseHours(%q) aceptó un valor malo", bad)
		}
	}
	if hours(90) != "1,5 h" || hoursInput(0) != "" || hoursInput(480) != "8" {
		t.Errorf("hours: %q %q %q", hours(90), hoursInput(0), hoursInput(480))
	}
}
