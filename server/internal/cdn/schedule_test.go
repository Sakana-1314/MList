package cdn

import (
	"testing"
	"time"
)

func at(day, hour, minute int) time.Time {
	return time.Date(2026, 12, day, hour, minute, 0, 0, time.Local)
}

func TestScheduleWindow(t *testing.T) {
	w := newSchedule(60, 360) // 01:00-06:00
	if !w.contains(at(3, 1, 0)) || !w.contains(at(3, 5, 59)) {
		t.Fatal("inside the window reported outside")
	}
	if w.contains(at(3, 0, 59)) || w.contains(at(3, 6, 0)) || w.contains(at(3, 12, 0)) {
		t.Fatal("outside the window reported inside")
	}
	if got := w.endAt(at(3, 2, 0)); !got.Equal(at(3, 6, 0)) {
		t.Fatalf("endAt = %v", got)
	}
	if got := w.nextStart(at(3, 2, 0)); !got.Equal(at(4, 1, 0)) {
		t.Fatalf("nextStart inside window = %v", got)
	}
	if got := w.nextStart(at(3, 12, 0)); !got.Equal(at(4, 1, 0)) {
		t.Fatalf("nextStart after window = %v", got)
	}
	if got := w.nextStart(at(3, 0, 30)); !got.Equal(at(3, 1, 0)) {
		t.Fatalf("nextStart before window = %v", got)
	}

	n := newSchedule(22*60, 6*60) // 22:00-06:00 crosses midnight
	if !n.contains(at(3, 23, 0)) || !n.contains(at(3, 3, 0)) || n.contains(at(3, 6, 0)) || n.contains(at(3, 12, 0)) {
		t.Fatal("overnight window membership wrong")
	}
	if got := n.endAt(at(3, 23, 0)); !got.Equal(at(4, 6, 0)) {
		t.Fatalf("overnight endAt late = %v", got)
	}
	if got := n.endAt(at(3, 3, 0)); !got.Equal(at(3, 6, 0)) {
		t.Fatalf("overnight endAt early = %v", got)
	}
	if got := n.nextStart(at(3, 3, 0)); !got.Equal(at(3, 22, 0)) {
		t.Fatalf("overnight nextStart = %v", got)
	}
}
