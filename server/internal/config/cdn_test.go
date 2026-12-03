package config

import "testing"

func TestCDNScheduleNormalize(t *testing.T) {
	cases := []struct{ in, want string }{
		{"01:00-06:00", "01:00-06:00"},
		{"1-6", "01:00-06:00"},
		{"22:30-6:15", "22:30-06:15"},
		{"06:00-01:00", "06:00-01:00"}, // overnight windows are valid
		{"", "01:00-06:00"},
		{"6:00-6:00", "01:00-06:00"}, // zero-length falls back
		{"abc", "01:00-06:00"},
		{"24:00-06:00", "01:00-06:00"},
	}
	for _, c := range cases {
		s := CDNSettings{Schedule: c.in}
		s.Normalize()
		if s.Schedule != c.want {
			t.Errorf("Normalize(%q).Schedule = %q, want %q", c.in, s.Schedule, c.want)
		}
	}
}

func TestCDNScheduleWindow(t *testing.T) {
	s := CDNSettings{Schedule: "1:30-5:45"}
	s.Normalize()
	start, end := s.ScheduleWindow()
	if start != 90 || end != 345 {
		t.Fatalf("window = %d-%d, want 90-345", start, end)
	}
}
