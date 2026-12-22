package report

import (
	"errors"
	"time"
)

// CompletedWindow returns the exclusive UTC boundary and the length of one
// completed period. Weeks run Monday through Sunday.
func CompletedWindow(now time.Time, period string) (time.Time, time.Duration, error) {
	now = now.UTC()
	switch period {
	case "1h":
		return now.Truncate(time.Hour), time.Hour, nil
	case "24h":
		return now.Truncate(24 * time.Hour), 24 * time.Hour, nil
	case "168h":
		monday := now.Truncate(24*time.Hour).AddDate(0, 0, -(int(now.Weekday())+6)%7)
		return monday, 7 * 24 * time.Hour, nil
	default:
		return time.Time{}, 0, errors.New("choose a completed hour, day or week")
	}
}
