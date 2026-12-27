package discord

import (
	"context"
	"errors"
	"time"

	"github.com/disgoorg/disgo/gateway"
	"github.com/j4v3l/SkyFeed/internal/health"
)

func (service *GatewayService) Status() health.DiscordStatus {
	state := "starting"
	if value := service.gatewayState.Load(); value != nil {
		state = *value
	}
	scheduler := service.outbound
	return health.DiscordStatus{
		Gateway:         state,
		LastHeartbeatAt: service.heartbeat.Load(),
		QueueDepth:      len(scheduler.emergency) + len(scheduler.alert) + len(scheduler.interaction) + len(scheduler.dashboard) + len(scheduler.report),
		Dropped:         scheduler.dropped.Load(),
		Alerts: health.AlertStatus{
			Delivered:      scheduler.delivered.Load(),
			LastDeliveryAt: scheduler.lastDelivery.Load(),
			Suppressed:     scheduler.suppressed.Load(),
			Failed:         scheduler.alertFailures.Load(),
		},
	}
}

func (service *GatewayService) setGatewayState(state string) {
	previous := service.gatewayState.Swap(&state)
	if previous == nil || (*previous == "connected") != (state == "connected") {
		service.onReady(state == "connected")
	}
}

// Disgo handles transient disconnects internally. Its synchronized Status
// also covers resumption, while the close handler signals terminal failures.
func (service *GatewayService) monitorGateway(ctx context.Context, status func() gateway.Status, ticks <-chan time.Time, closed <-chan struct{}) error {
	defer service.setGatewayState("disconnected")
	for ctx.Err() == nil {
		if status() == gateway.StatusReady {
			service.setGatewayState("connected")
		} else {
			service.setGatewayState("reconnecting")
		}
		select {
		case <-ctx.Done():
			return nil
		case <-closed:
			if ctx.Err() != nil {
				return nil
			}
			return errors.New("discord gateway closed without automatic recovery")
		case <-ticks:
		}
	}
	return nil
}
