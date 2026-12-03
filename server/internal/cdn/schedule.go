package cdn

import "time"

// schedule is the daily warming window in server local time. start and end are
// minutes after midnight; start > end means the window crosses midnight.
type schedule struct {
	start, end int
}

func newSchedule(start, end int) schedule { return schedule{start: start, end: end} }

// contains reports whether t lies inside the window. The end minute is
// exclusive, so a pass stops exactly when the window closes.
func (w schedule) contains(t time.Time) bool {
	m := t.Hour()*60 + t.Minute()
	if w.start < w.end {
		return m >= w.start && m < w.end
	}
	return m >= w.start || m < w.end
}

// nextStart returns the next window opening strictly after t.
func (w schedule) nextStart(t time.Time) time.Time {
	day := time.Date(t.Year(), t.Month(), t.Day(), w.start/60, w.start%60, 0, 0, t.Location())
	if !day.After(t) {
		day = day.AddDate(0, 0, 1)
	}
	return day
}

// endAt returns the moment the window containing (or following) t closes.
func (w schedule) endAt(t time.Time) time.Time {
	end := time.Date(t.Year(), t.Month(), t.Day(), w.end/60, w.end%60, 0, 0, t.Location())
	if !end.After(t) {
		end = end.AddDate(0, 0, 1)
	}
	return end
}

// sleepUntil waits for t and reports false when the service stopped first.
func sleepUntil(t time.Time, stop <-chan struct{}) bool {
	d := time.Until(t)
	if d <= 0 {
		return true
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-stop:
		return false
	}
}
