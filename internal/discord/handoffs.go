package discord

import (
	"fmt"
	"strings"
	"time"

	"github.com/j4v3l/SkyFeed/internal/discord/render"
	"github.com/j4v3l/SkyFeed/internal/track"
)

type coverageReader interface {
	Coverage(string) []track.CoverageSpan
}

func (router *Router) handleHandoffs(session Session, responder InteractionResponder) error {
	reader, ok := router.tracks.(coverageReader)
	if !ok {
		return responder.CreateMessage(errorMessage("Coverage history is unavailable."))
	}
	snapshot := router.snapshotForSession(session)
	if _, visible := snapshot.LookupICAO(session.Query); !visible {
		return responder.CreateMessage(errorMessage("This aircraft is no longer visible in the selected view."))
	}
	spans := reader.Coverage(session.Query)
	approved := router.feederSummaries()
	if len(spans) == 0 {
		return responder.CreateMessage(infoMessage("Feeder handoffs", "No coverage samples yet. Try again after the next receiver update."))
	}
	card := render.CardModel{
		View: "Feeder handoffs", Status: render.InlineCode(session.Query) + " · Community coverage",
		Purpose:   "Recent reporting changes, oldest first. Samples show receiver visibility and cannot establish the flight path.",
		Timestamp: router.now(), Footer: "Private • Up to 12 changes in the last 15 minutes",
	}
	for i, span := range spans {
		names := make([]string, 0, len(span.Feeders))
		for _, id := range span.Feeders {
			if f, ok := approved[id]; ok && f.Enabled {
				names = append(names, render.PlainText(f.DisplayName))
			}
		}
		title := "Coverage"
		switch {
		case len(names) == 0:
			title = "Coverage unavailable"
		case len(names) > 1:
			title = "Overlap"
		case i > 0 && !span.GapBefore:
			title = "Coverage change"
		}
		lines := []string{fmt.Sprintf("<t:%d:T> to <t:%d:T>", span.From.Unix(), span.Through.Unix())}
		if span.From.Equal(span.Through) {
			lines[0] = fmt.Sprintf("<t:%d:T>", span.From.Unix())
		}
		if i > 0 && span.GapBefore {
			lines = append(lines, "**Sampling gap** "+span.From.Sub(spans[i-1].Through).Round(time.Second).String())
		}
		if len(names) == 0 {
			lines = append(lines, "No currently approved names to show.")
		} else {
			line := strings.Join(names, " + ")
			if span.Truncated {
				line += " · additional receivers omitted"
			}
			lines = append(lines, render.Truncate(line, 340))
		}
		title = fmt.Sprintf("%d. %s", i+1, title)
		card.Sections = append(card.Sections, render.FactGroup{Title: title, Lines: lines})
	}
	return responder.CreateMessage(render.SafeMessage(render.Card(card), true))
}
