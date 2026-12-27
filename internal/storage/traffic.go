package storage

import "time"

// TrafficWindow contains aggregate counts only. An unmeasured hour from an
// older database is distinct from both an outage and a sampled empty sky.
type TrafficWindow struct {
	From, To                                             time.Time
	Observations, Messages, PeakTracked, EmergencyEvents int64
	MaximumRangeNM                                       float64
	SampledMinutes, LegacyHours                          int
}

func (w TrafficWindow) MissingMinutes() int {
	return max(0, int(w.To.Sub(w.From)/time.Minute)-w.SampledMinutes-60*w.LegacyHours)
}

func (w TrafficWindow) Complete() bool {
	return w.To.After(w.From) && w.LegacyHours == 0 && w.MissingMinutes() == 0
}

type TrafficComparison struct {
	Previous, Recent TrafficWindow
}
