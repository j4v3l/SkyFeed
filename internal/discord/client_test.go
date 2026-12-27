package discord

import (
	"errors"
	"strings"
	"testing"

	d "github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/storage"
)

func TestBoundedNonce(t *testing.T) {
	t.Parallel()

	first := boundedNonce("skyfeed-dashboard-1540822642976751696")
	second := boundedNonce("skyfeed-dashboard-1540822642976751696")
	different := boundedNonce("skyfeed-dashboard-1540822642976751697")

	if len(first) > 25 {
		t.Fatalf("nonce length = %d, want at most 25", len(first))
	}
	if first != second {
		t.Fatal("nonce is not deterministic")
	}
	if first == different {
		t.Fatal("distinct inputs produced the same nonce")
	}
}

func TestBoundAlertDestinationFallsBackToInterestingChannel(t *testing.T) {
	bindings := []storage.ChannelBinding{{Purpose: "interesting", ChannelID: 42}}
	destination, purpose := boundAlertDestination(bindings, "high-interest")
	if destination != 42 || purpose != "interesting" {
		t.Fatalf("destination = %d/%q", destination, purpose)
	}

	bindings = append(bindings, storage.ChannelBinding{Purpose: "high-interest", ChannelID: 84})
	destination, purpose = boundAlertDestination(bindings, "high-interest")
	if destination != 84 || purpose != "high-interest" {
		t.Fatalf("dedicated destination = %d/%q", destination, purpose)
	}
}

func TestAlertDestinationRoutesPriorityInterestingAircraft(t *testing.T) {
	purpose, category := alertDestination(domain.Alert{Type: domain.RuleInteresting, InterestingPriority: true})
	if purpose != "high-interest" || category != "high-interest" {
		t.Fatalf("destination = %q/%q", purpose, category)
	}
	purpose, category = alertDestination(domain.Alert{Type: domain.RuleInteresting})
	if purpose != "interesting" || category != "interesting" {
		t.Fatalf("ordinary destination = %q/%q", purpose, category)
	}
}

func TestUnknownDiscordMessageClassification(t *testing.T) {
	if !isUnknownDiscordMessage(&rest.Error{Code: rest.JSONErrorCodeUnknownMessage}) {
		t.Fatal("unknown-message response was not recognized")
	}
	if isUnknownDiscordMessage(&rest.Error{Code: rest.JSONErrorCodeUnknownChannel}) {
		t.Fatal("unrelated Discord error was treated as an unknown message")
	}
	if isUnknownDiscordMessage(errors.New("network failure")) {
		t.Fatal("non-Discord error was treated as an unknown message")
	}
}

type attachmentStub struct {
	rest.Interactions
	fail    error
	updates []d.MessageUpdate
}

func (s *attachmentStub) UpdateInteractionResponse(_ snowflake.ID, _ string, update d.MessageUpdate, _ ...rest.RequestOpt) (*d.Message, error) {
	if _, err := update.ToBody(); err != nil {
		return nil, err
	}
	s.updates = append(s.updates, update)
	if len(s.updates) == 1 {
		return nil, s.fail
	}
	return &d.Message{}, nil
}

func TestRadarUploadFallbackKeepsPrivateControlsAndClearsOldImage(t *testing.T) {
	r, _, _ := testBoard(t)
	for _, code := range []rest.JSONErrorCode{rest.JSONErrorCodeLackPermissionsToPerformAction, rest.JSONErrorCodeRequestEntityTooLarge, rest.JSONErrorCodeFileUploadedExceedsMaximumSize} {
		msg := commandCard(t, r, CommandRequest{Name: "radar"})
		api := &attachmentStub{fail: &rest.Error{Code: code}}
		edit := deferredEditor(api, 1, "synthetic")
		if err := edit(messageUpdate(msg).RetainAttachments()); err != nil {
			t.Fatal(err)
		}
		if len(api.updates) != 2 {
			t.Fatalf("expected one fallback for %d", code)
		}
		before, after := api.updates[0], api.updates[1]
		if len(before.Files) != 1 || (*before.Embeds)[0].Image == nil || before.Attachments == nil || len(*before.Attachments) != 1 {
			t.Fatal("initial response lost its file")
		}
		if len(after.Files) != 0 || after.Attachments == nil || len(*after.Attachments) != 0 || (*after.Embeds)[0].Image != nil {
			t.Fatal("fallback retained an old image")
		}
		if after.Components == nil || len(*after.Components) != len(msg.Components) || after.AllowedMentions == nil || !strings.Contains((*after.Embeds)[0].Description, "Traffic list") {
			t.Fatal("missing flight controls, mention policy or list hint")
		}
	}
}

func TestRadarDoesNotRetryAnAmbiguousOrUnrelatedFailure(t *testing.T) {
	r, _, _ := testBoard(t)
	for _, err := range []error{nil, errors.New("timeout"), &rest.Error{Code: rest.JSONErrorCodeUnknownMessage}} {
		msg := commandCard(t, r, CommandRequest{Name: "radar"})
		api := &attachmentStub{fail: err}
		got := deferredEditor(api, 1, "synthetic")(messageUpdate(msg))
		if got != err || len(api.updates) != 1 {
			t.Fatal("unexpected upload retry")
		}
	}
	api := &attachmentStub{fail: &rest.Error{Code: rest.JSONErrorCodeLackPermissionsToPerformAction}}
	got := deferredEditor(api, 1, "synthetic")(messageUpdate(commandCard(t, r, CommandRequest{Name: "help"})))
	if got != api.fail || len(api.updates) != 1 {
		t.Fatal("retried a text-only message")
	}
}
