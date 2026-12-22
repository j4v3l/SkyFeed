package domain

import (
	"errors"
	"strings"
	"time"
)

// QuietHours uses local wall-clock minutes, with an inclusive start and an
// exclusive end. The zero value leaves all notifications enabled.
type QuietHours struct {
	StartMinute, EndMinute int
	Location               *time.Location
}

func NewQuietHours(start, end int, zone string) (QuietHours, error) {
	if start < 0 || start >= 1440 || end < 0 || end >= 1440 || start == end {
		return QuietHours{}, errors.New("choose two distinct times between 00:00 and 23:59")
	}
	if zone == "" || zone == "Local" || len(zone) > 64 || strings.ContainsAny(zone, "\x00\r\n\t") {
		return QuietHours{}, errors.New("choose an IANA time zone or UTC")
	}
	location, err := time.LoadLocation(zone)
	if err != nil {
		return QuietHours{}, errors.New("choose an IANA time zone such as America/New_York or UTC")
	}
	return QuietHours{StartMinute: start, EndMinute: end, Location: location}, nil
}

func (q QuietHours) Contains(at time.Time) bool {
	if q.Location == nil {
		return false
	}
	local := at.In(q.Location)
	minute := local.Hour()*60 + local.Minute()
	if q.StartMinute > q.EndMinute {
		return minute >= q.StartMinute || minute < q.EndMinute
	}
	return minute >= q.StartMinute && minute < q.EndMinute
}
