package discord

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/disgoorg/disgo/gateway"
	"github.com/j4v3l/SkyFeed/internal/config"
)

func TestGatewayReadinessFollowsDisconnectResumeAndClose(t *testing.T) {
	for _, fatal := range []bool{true, false} {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		changes := make(chan bool, 8)
		service := NewGatewayService(config.Discord{}, nil, nil, func(ready bool) { changes <- ready })
		ticks := make(chan time.Time, 1)
		closed := make(chan struct{})
		done := make(chan error, 1)
		sequence := []gateway.Status{gateway.StatusReady, gateway.StatusDisconnected, gateway.StatusReady}
		if service.Status().Gateway != "starting" {
			t.Fatal("expected startup")
		}
		go func() {
			done <- service.monitorGateway(ctx, func() gateway.Status {
				current := sequence[0]
				sequence = sequence[1:]
				return current
			}, ticks, closed)
		}()
		check := func(expected bool, name string) {
			t.Helper()
			select {
			case got := <-changes:
				if got != expected || service.Status().Gateway != name {
					t.Fatalf("ready=%v state=%s", got, service.Status().Gateway)
				}
			case <-time.After(time.Second):
				t.Fatalf("no transition to %s", name)
			}
		}
		check(true, "connected")
		ticks <- time.Time{}
		check(false, "reconnecting")
		ticks <- time.Time{}
		check(true, "connected")
		if fatal {
			close(closed)
		} else {
			cancel()
		}
		check(false, "disconnected")
		if err := <-done; (err != nil) != fatal {
			t.Fatalf("terminal=%v error=%v", fatal, err)
		}
		cancel()
	}
}

func TestAlertOutcomesAreCountedOnce(t *testing.T) {
	service := NewGatewayService(config.Discord{}, nil, nil, nil)
	s := service.outbound
	s.retryBase = 0
	run := func(priority Priority, err error) {
		s.execute(t.Context(), OutboundJob{Priority: priority, Retryable: true, Run: func(context.Context) error { return err }})
	}
	run(PriorityDashboard, nil)
	run(PriorityAlert, errSuppressed)
	run(PriorityAlert, errors.New("send failed"))
	alerts := service.Status().Alerts
	if alerts.Delivered != 0 || alerts.LastDeliveryAt != nil || alerts.Suppressed != 1 || alerts.Failed != 1 || s.Stats().Retried != 2 || s.Stats().Succeeded != 1 {
		t.Fatalf("alerts=%+v stats=%+v", alerts, s.Stats())
	}
	run(PriorityEmergency, nil)
	alerts = service.Status().Alerts
	if alerts.Delivered != 1 || alerts.LastDeliveryAt == nil || alerts.LastDeliveryAt.IsZero() {
		t.Fatalf("alerts=%+v", alerts)
	}
}
