package render

import (
	"fmt"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/storage"
)

func TrafficComparison(value storage.TrafficComparison, name, label string, units domain.UnitSystem, now time.Time) discord.Embed {
	recent, previous := value.Recent, value.Previous
	model := CardModel{
		View: "Traffic comparison", Timestamp: now,
		Status:  Labeled("Feeder", name) + " · Last two completed UTC " + label,
		Purpose: "Sightings count repeated observations. Unique aircraft cannot be derived from these totals.",
		Footer:  "One sample in a minute marks it covered • Sampling rates can vary",
	}
	change := FactGroup{Title: "Change from previous period"}
	if recent.Complete() && previous.Complete() {
		change.Lines = []string{
			Facts(fmt.Sprintf("**Sightings** %+d", recent.Observations-previous.Observations), fmt.Sprintf("**Messages** %+d", recent.Messages-previous.Messages)),
			Facts(fmt.Sprintf("**Peak tracked** %+d", recent.PeakTracked-previous.PeakTracked), fmt.Sprintf("**Emergencies** %+d", recent.EmergencyEvents-previous.EmergencyEvents)),
		}
	} else {
		change.Lines = []string{"Change unavailable because one or both periods have missing or unmeasured minutes."}
		model.Color = Caution
	}
	model.Sections = []FactGroup{trafficWindow("Most recent", recent, units), trafficWindow("Previous", previous, units), change}
	return Card(model)
}

func trafficWindow(label string, w storage.TrafficWindow, units domain.UnitSystem) FactGroup {
	const layout = "02 Jan 2006 15:04"
	group := FactGroup{Title: label, Lines: []string{w.From.UTC().Format(layout) + " to " + w.To.UTC().Format(layout) + " UTC"}}
	coverage := fmt.Sprintf("**Sampled** %d min · **Missing** %d min", w.SampledMinutes, w.MissingMinutes())
	if w.LegacyHours > 0 {
		coverage += fmt.Sprintf("\n**Unknown coverage** %d older hourly records", w.LegacyHours)
	}
	group.Lines = append(group.Lines, coverage)
	if w.SampledMinutes == 0 && w.LegacyHours == 0 && w.Observations == 0 && w.Messages == 0 && w.EmergencyEvents == 0 {
		group.Lines = append(group.Lines, "No traffic samples recorded.")
		return group
	}
	group.Lines = append(group.Lines,
		Facts(fmt.Sprintf("**Sightings** %d", w.Observations), fmt.Sprintf("**Messages** %d", w.Messages)),
		Facts(fmt.Sprintf("**Peak tracked** %d", w.PeakTracked), fmt.Sprintf("**Emergencies** %d", w.EmergencyEvents)))
	if w.MaximumRangeNM > 0 {
		group.Lines = append(group.Lines, Labeled("Maximum range", unitsFor(units).distanceNM(w.MaximumRangeNM)))
	}
	return group
}
