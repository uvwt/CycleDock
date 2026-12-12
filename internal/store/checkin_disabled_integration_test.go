package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/uvwt/CycleDock/internal/domain"
)

func TestCheckinDisabledPreservesHistoryAndSchedule(t *testing.T) {
	s := requireIntegration(t)
	ctx := context.Background()
	f := newFixture(t, s, domain.CardKindOngoing)
	criteria := "Healthy when all checks pass."
	card, err := s.UpdateCard(ctx, f.WorkspaceID, f.CardID, UpdateCardParams{CheckinCriteria: &criteria})
	if err != nil || card.CheckinDisabled {
		t.Fatalf("check-in should be enabled by default: disabled=%v err=%v", card.CheckinDisabled, err)
	}
	write := AgentCheckInParams{WorkspaceID: f.WorkspaceID, CardID: f.CardID, SourceID: f.Agent2ID,
		Status: domain.CheckinCritical, Content: "initial check-in", IdempotencyKey: "initial-checkin"}
	first, _, err := s.AddAgentCheckIn(ctx, write)
	if err != nil {
		t.Fatal(err)
	}
	checkList := func(health string, want bool) {
		t.Helper()
		result, err := s.ListCardsForAgent(ctx, AgentListCardsParams{WorkspaceID: f.WorkspaceID, ProjectID: f.ProjectID, Kind: "ongoing", Health: health})
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range result.Items {
			if item.CardID == f.CardID {
				if !want {
					t.Fatalf("disabled card matched %q", health)
				}
				return
			}
		}
		if want {
			t.Fatalf("enabled card did not match %q", health)
		}
	}
	checkList("abnormal", true)
	schedule := mustCreateScheduleForTest(t, s, f)
	disabled := true
	if _, err := s.UpdateCard(ctx, f.WorkspaceID, f.CardID, UpdateCardParams{CheckinDisabled: &disabled}); err != nil {
		t.Fatal(err)
	}
	for _, status := range []string{"healthy", "warning", "critical", "acknowledged", "abnormal"} {
		checkList(status, false)
	}
	if h, err := s.Health(ctx, f.WorkspaceID, f.CardID); err != nil || h != domain.CheckinUnknown {
		t.Fatalf("hidden health: %s, %v", h, err)
	}
	write.IdempotencyKey = "after-toggle"
	if _, _, err := s.AddAgentCheckIn(ctx, write); !errors.Is(err, domain.ErrCheckinDisabled) {
		t.Fatalf("standalone check-in should be refused: %v", err)
	}
	_, err = s.CreateScheduleTurn(ctx, f.WorkspaceID, schedule, time.Now().UTC(), "still scheduled")
	if err != nil {
		t.Fatal(err)
	}
	claim, err := s.ClaimNextTurnAttempt(ctx, f.WorkspaceID, f.AgentID, time.Now().UTC(), DefaultClaimLease)
	if err != nil || claim == nil {
		t.Fatalf("claim after disabling: %v", err)
	}
	if _, _, err := s.AddAttemptEvent(ctx, AttemptEventParams{WorkspaceID: f.WorkspaceID, CardID: f.CardID,
		AttemptID: claim.Attempt.ID, RunnerSourceID: f.AgentID, Type: domain.EventTypeCheckin,
		Checkin: &write.Status, Content: "blocked", IdempotencyKey: "blocked-checkin"}); !errors.Is(err, domain.ErrCheckinDisabled) {
		t.Fatalf("attempt check-in should be refused: %v", err)
	}
	if err := s.CompleteAttempt(ctx, f.WorkspaceID, f.CardID, claim.Attempt.ID, f.AgentID, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	events, err := s.ListCardEvents(ctx, f.WorkspaceID, f.CardID)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, event := range events {
		if event.EventType == string(domain.EventTypeCheckin) {
			count++
			if event.ID != first {
				t.Fatalf("unexpected persisted check-in: %s", event.ID)
			}
		}
	}
	if count != 1 {
		t.Fatalf("expected one preserved check-in, got %d", count)
	}
	disabled = false
	card, err = s.UpdateCard(ctx, f.WorkspaceID, f.CardID, UpdateCardParams{CheckinDisabled: &disabled})
	if err != nil || card.CheckinDisabled || card.CheckinCriteria.String != criteria {
		t.Fatalf("re-enable should restore saved criteria: %+v, %v", card.CheckinCriteria, err)
	}
	checkList("abnormal", true)
	if _, reused, err := s.AddAgentCheckIn(ctx, write); err != nil || reused {
		t.Fatalf("re-enabled check-in: reused=%v err=%v", reused, err)
	}
}

func TestCheckinDisabledRejectsNonOngoing(t *testing.T) {
	s := requireIntegration(t)
	for _, kind := range []domain.CardKind{domain.CardKindTodo, domain.CardKindDiscussion} {
		f := newFixture(t, s, domain.CardKindTodo)
		if kind == domain.CardKindDiscussion {
			card, err := s.CreateDiscussion(context.Background(), f.WorkspaceID, f.ProjectID, f.HumanID)
			if err != nil {
				t.Fatal(err)
			}
			f.CardID = card.ID
		}
		disabled := true
		if _, err := s.UpdateCard(context.Background(), f.WorkspaceID, f.CardID, UpdateCardParams{CheckinDisabled: &disabled}); !errors.Is(err, domain.ErrInvalidTransition) {
			t.Fatalf("%s should reject switch: %v", kind, err)
		}
	}
}
