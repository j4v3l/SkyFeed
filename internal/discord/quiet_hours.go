package discord

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/j4v3l/SkyFeed/internal/domain"
)

func (router *Router) handleQuietHours(request CommandRequest, responder InteractionResponder) error {
	start := strings.TrimSpace(request.Strings["start"])
	end := strings.TrimSpace(request.Strings["end"])
	zone := strings.TrimSpace(request.Strings["timezone"])
	clear := request.Bools["clear"]
	set := start != "" || end != "" || zone != ""
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var schedule domain.QuietHours
	var err error
	switch {
	case clear && set:
		return responder.CreateMessage(errorMessage("Use clear by itself to remove your schedule."))
	case set:
		from, ok1 := parseMinute(start)
		to, ok2 := parseMinute(end)
		if !ok1 || !ok2 {
			return responder.CreateMessage(errorMessage("Supply both start and end in 24-hour HH:MM format."))
		}
		if zone == "" {
			zone = "UTC"
		}
		schedule, err = domain.NewQuietHours(from, to, zone)
		if err != nil {
			return responder.CreateMessage(errorMessage(err.Error()))
		}
	case !clear:
		schedule, err = router.repository.QuietHours(ctx, request.GuildID, request.UserID)
		if err != nil {
			return responder.CreateMessage(errorMessage("Your quiet hours could not be loaded."))
		}
	}
	if set || clear {
		if router.ensureGuild(ctx, request.GuildID) != nil || router.repository.SetQuietHours(ctx, request.GuildID, request.UserID, schedule) != nil {
			return responder.CreateMessage(errorMessage("Your quiet hours could not be saved."))
		}
		router.requestRuleReload()
	}
	text := "Quiet hours are off. Supply a start and end to pause your personal watches each day."
	if schedule.Location != nil {
		text = fmt.Sprintf("Your personal watches pause daily from %02d:%02d to %02d:%02d in %s. Server watches and emergency alerts continue. Skipped matches are not replayed.", schedule.StartMinute/60, schedule.StartMinute%60, schedule.EndMinute/60, schedule.EndMinute%60, schedule.Location)
	}
	return responder.CreateMessage(infoMessage("Personal quiet hours", text))
}

func parseMinute(input string) (int, bool) {
	value, err := time.Parse("15:04", input)
	if err != nil || value.Format("15:04") != input {
		return 0, false
	}
	return value.Hour()*60 + value.Minute(), true
}
