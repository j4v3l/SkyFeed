package health

import (
	"time"

	"github.com/j4v3l/SkyFeed/internal/buildinfo"
	"github.com/j4v3l/SkyFeed/internal/domain"
)

// StatusV1 is an allowlist. Never serialize the diagnostic snapshot here.
// It includes component messages and the configured public disclosure.
type StatusV1 struct {
	APIVersion    int           `json:"api_version"`
	Version       string        `json:"version"`
	Commit        string        `json:"commit"`
	Status        string        `json:"status"`
	Live          bool          `json:"live"`
	Ready         bool          `json:"ready"`
	UptimeSeconds int64         `json:"uptime_seconds"`
	Source        SourceStatus  `json:"source"`
	Discord       DiscordStatus `json:"discord"`
}

type SourceStatus struct {
	Provider   domain.ProviderID `json:"provider"`
	AgeSeconds *int64            `json:"age_seconds"`
}

type DiscordStatus struct {
	Gateway         string      `json:"gateway"`
	LastHeartbeatAt *time.Time  `json:"last_heartbeat_at"`
	QueueDepth      int         `json:"queue_depth"`
	Dropped         uint64      `json:"dropped"`
	Alerts          AlertStatus `json:"alerts"`
}

type AlertStatus struct {
	LastDeliveryAt *time.Time `json:"last_delivery_at"`
	Delivered      uint64     `json:"delivered"`
	Suppressed     uint64     `json:"suppressed"`
	Failed         uint64     `json:"failed"`
}

func (s *State) SetSource(provider domain.ProviderID, fetched time.Time) {
	s.mu.Lock()
	s.provider, s.fetched = provider, fetched
	s.mu.Unlock()
}

func (s *State) SetDiscordStatusProvider(provider func() DiscordStatus) {
	s.mu.Lock()
	s.discord = provider
	s.mu.Unlock()
}

func (s *State) discordStatus() DiscordStatus {
	s.mu.RLock()
	get := s.discord
	s.mu.RUnlock()
	if get == nil {
		return DiscordStatus{Gateway: "disabled"}
	}
	status := get()
	switch status.Gateway {
	case "starting", "connected", "reconnecting", "disconnected", "disabled":
	default:
		status.Gateway = "unknown"
	}
	return status
}

func (s *State) Status(now time.Time) StatusV1 {
	view := s.View(now)
	s.mu.RLock()
	provider, fetched := s.provider, s.fetched
	s.mu.RUnlock()
	if !provider.Known() {
		provider = domain.ProviderUnknown
	}
	src := SourceStatus{Provider: provider}
	if !fetched.IsZero() {
		age := max(int64(now.Sub(fetched)/time.Second), 0)
		src.AgeSeconds = &age
	}
	build := buildinfo.Current()
	return StatusV1{
		APIVersion:    1,
		Version:       build.Version,
		Commit:        build.Commit,
		Status:        view.Status,
		Live:          view.Live,
		Ready:         view.Ready,
		UptimeSeconds: int64(view.Uptime / time.Second),
		Source:        src,
		Discord:       view.Discord,
	}
}
