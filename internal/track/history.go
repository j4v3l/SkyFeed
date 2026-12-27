package track

import "time"

// pointHistory grows with the observed track, stopping at the configured
// sample limit. A full track reuses its oldest slot. All operations run under
// the store lock. Only callers that request a summary or plot need a copy.
type pointHistory struct {
	slots        []Point
	first, count int
}

func (h *pointHistory) add(p Point, limit int) {
	if limit <= 0 {
		return
	}
	if h.count == len(h.slots) {
		if h.count == limit {
			h.slots[h.first] = p
			h.first = (h.first + 1) % limit
			return
		}
		grown := make([]Point, min(limit, max(32, 2*h.count)))
		h.copyTo(grown)
		h.slots = grown
		h.first = 0
	}
	h.slots[(h.first+h.count)%len(h.slots)] = p
	h.count++
}

func (h *pointHistory) expire(cutoff time.Time) bool {
	previous := h.count
	for h.count > 0 && h.slots[h.first].At.Before(cutoff) {
		h.slots[h.first] = Point{}
		h.first = (h.first + 1) % len(h.slots)
		h.count--
	}
	return h.count != previous
}

// latest requires a nonempty history.
func (h *pointHistory) latest() time.Time {
	return h.slots[(h.first+h.count-1)%len(h.slots)].At
}

func (h *pointHistory) copyTo(dst []Point) {
	n := min(h.count, len(h.slots)-h.first)
	copy(dst, h.slots[h.first:h.first+n])
	copy(dst[n:], h.slots[:h.count-n])
}

func (h *pointHistory) snapshot() []Point {
	points := make([]Point, h.count)
	h.copyTo(points)
	return points
}
