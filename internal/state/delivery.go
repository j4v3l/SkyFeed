package state

import (
	"sync"
	"time"

	"github.com/j4v3l/SkyFeed/internal/domain"
)

// deliveryMeter keeps constant-size totals. The receiver clock cannot extend a
// delivery window. A stats poll or failed aircraft poll can republish an old
// local frame, so only count fresh aircraft fetches.
type deliveryMeter struct {
	mu        sync.Mutex
	lastFetch time.Time
	totals    domain.FeederDelivery
}

func (meter *deliveryMeter) observe(snapshot *domain.Snapshot, now time.Time) {
	if snapshot.FetchedAt.IsZero() {
		return
	}
	switch snapshot.Health.Aircraft.Status {
	case domain.HealthDisabled, domain.HealthOffline, domain.HealthStale:
		return
	}
	meter.mu.Lock()
	defer meter.mu.Unlock()
	d := &meter.totals
	if snapshot.FetchedAt.Equal(meter.lastFetch) || now.Before(d.Last) {
		return
	}
	meter.lastFetch = snapshot.FetchedAt
	if d.First.IsZero() {
		d.First = now
	} else if gap := now.Sub(d.Last) - agentDeliveryTimeout; gap > 0 {
		d.Gaps++
		d.Unavailable += gap
		d.LastGap = gap
		d.LastRecovery = now
	}
	d.Last = now
}

func (meter *deliveryMeter) report(now time.Time) domain.FeederDelivery {
	meter.mu.Lock()
	d := meter.totals
	meter.mu.Unlock()
	if !d.Last.IsZero() {
		if gap := now.Sub(d.Last) - agentDeliveryTimeout; gap > 0 {
			d.Gaps++
			d.CurrentGap = gap
			d.Unavailable += gap
		}
	}
	return d
}

// DeliveryStats is for private administration. Keep it out of public snapshots.
func (manager *FeederManager) DeliveryStats() map[domain.FeederID]domain.FeederDelivery {
	manager.mu.RLock()
	defer manager.mu.RUnlock()
	now := manager.now()
	reports := make(map[domain.FeederID]domain.FeederDelivery, len(manager.feeders))
	for id, entry := range manager.feeders {
		if entry.descriptor.Enabled {
			reports[id] = entry.delivery.report(now)
		}
	}
	return reports
}
