package store

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
)

func TestExternalOAuthAttemptOwnershipAndCardScopedClaim(t *testing.T) {
	s := requireIntegration(t)
	f := newFixture(t, s, domain.CardKindTodo)
	ctx := context.Background()

	oauthA, err := s.CreateSource(ctx, f.WorkspaceID, domain.SourceKindOAuthClient, "External A")
	if err != nil {
		t.Fatal(err)
	}
	oauthB, err := s.CreateSource(ctx, f.WorkspaceID, domain.SourceKindOAuthClient, "External B")
	if err != nil {
		t.Fatal(err)
	}

	first, err := s.SubmitAgentTurn(
		ctx, f.WorkspaceID, f.CardID, oauthA.ID,
		"execute external work", "external-turn-1",
		uuid.NullUUID{}, domain.DispatchModeEnqueue, domain.TurnIntentFollowUp,
	)
	if err != nil || first.Reused || first.EventID == uuid.Nil || first.TurnID == uuid.Nil {
		t.Fatalf("submit agent turn: %+v err=%v", first, err)
	}
	replayed, err := s.SubmitAgentTurn(
		ctx, f.WorkspaceID, f.CardID, oauthA.ID,
		"execute external work", "external-turn-1",
		uuid.NullUUID{}, domain.DispatchModeEnqueue, domain.TurnIntentFollowUp,
	)
	if err != nil || !replayed.Reused || replayed.TurnID != first.TurnID || replayed.EventID != first.EventID {
		t.Fatalf("replay agent turn: %+v err=%v", replayed, err)
	}
	if _, err := s.SubmitAgentTurn(
		ctx, f.WorkspaceID, f.CardID, oauthA.ID,
		"changed work", "external-turn-1",
		uuid.NullUUID{}, domain.DispatchModeEnqueue, domain.TurnIntentFollowUp,
	); !errors.Is(err, domain.ErrIdempotencyMismatch) {
		t.Fatalf("mismatched turn replay error=%v", err)
	}

	otherCard, err := s.CreateTodoCard(
		ctx, f.WorkspaceID, f.ProjectID, f.HumanID,
		"Other card", "", uuid.NullUUID{}, 1,
	)
	if err != nil {
		t.Fatal(err)
	}
	otherTurn, err := s.SubmitAgentTurn(
		ctx, f.WorkspaceID, otherCard.ID, oauthA.ID,
		"must stay on the other card", "external-turn-other",
		uuid.NullUUID{}, domain.DispatchModeEnqueue, domain.TurnIntentFollowUp,
	)
	if err != nil {
		t.Fatal(err)
	}

	start := make(chan struct{})
	type result struct {
		source uuid.UUID
		claim  CardAttemptClaimResult
		err    error
	}
	results := make(chan result, 2)
	var wg sync.WaitGroup
	for _, sourceID := range []uuid.UUID{oauthA.ID, oauthB.ID} {
		wg.Add(1)
		go func(sourceID uuid.UUID) {
			defer wg.Done()
			<-start
			claim, err := s.ClaimCardTurnAttempt(
				ctx, f.WorkspaceID, f.CardID, sourceID,
				time.Now().UTC(), time.Minute,
			)
			results <- result{source: sourceID, claim: claim, err: err}
		}(sourceID)
	}
	close(start)
	wg.Wait()
	close(results)

	var winner result
	successes := 0
	for item := range results {
		if item.err == nil {
			successes++
			winner = item
			continue
		}
		if !errors.Is(item.err, domain.ErrConflict) {
			t.Fatalf("unexpected concurrent claim error=%v", item.err)
		}
	}
	if successes != 1 {
		t.Fatalf("claim successes=%d want 1", successes)
	}
	if winner.claim.Turn.ID != first.TurnID || winner.claim.Attempt.CardID != f.CardID {
		t.Fatalf("claim escaped target card: %+v first=%+v", winner.claim, first)
	}

	retry, err := s.ClaimCardTurnAttempt(
		ctx, f.WorkspaceID, f.CardID, winner.source,
		time.Now().UTC(), time.Minute,
	)
	if err != nil || !retry.Reused || retry.Attempt.ID != winner.claim.Attempt.ID {
		t.Fatalf("claim retry=%+v err=%v", retry, err)
	}

	other := oauthA.ID
	if winner.source == oauthA.ID {
		other = oauthB.ID
	}
	if err := s.HeartbeatAttemptOwned(
		ctx, f.WorkspaceID, f.CardID, winner.claim.Attempt.ID, other,
		time.Now().UTC(), time.Minute,
	); !errors.Is(err, domain.ErrAttemptNotCurrent) {
		t.Fatalf("other source heartbeat error=%v", err)
	}
	if _, _, err := s.ReportAttemptProgress(ctx, AttemptProgressParams{
		WorkspaceID: f.WorkspaceID, CardID: f.CardID,
		AttemptID: winner.claim.Attempt.ID, RunnerSourceID: other,
		Stage: "steal", Summary: "must fail", LeaseDuration: time.Minute,
	}); !errors.Is(err, domain.ErrAttemptNotCurrent) {
		t.Fatalf("other source progress error=%v", err)
	}
	if err := s.CompleteAttempt(
		ctx, f.WorkspaceID, f.CardID, winner.claim.Attempt.ID, other,
		time.Now().UTC(),
	); !errors.Is(err, domain.ErrAttemptNotCurrent) {
		t.Fatalf("other source complete error=%v", err)
	}

	progressID, reusedProgress, err := s.ReportAttemptProgress(ctx, AttemptProgressParams{
		WorkspaceID: f.WorkspaceID, CardID: f.CardID,
		AttemptID: winner.claim.Attempt.ID, RunnerSourceID: winner.source,
		Stage: "verify", Summary: "ownership verified",
		EventContent:   "external attempt ownership verified",
		IdempotencyKey: "external-progress-1", LeaseDuration: time.Minute,
	})
	if err != nil || reusedProgress || progressID == uuid.Nil {
		t.Fatalf("winner progress id=%s reused=%v err=%v", progressID, reusedProgress, err)
	}
	replayedProgressID, reusedProgress, err := s.ReportAttemptProgress(ctx, AttemptProgressParams{
		WorkspaceID: f.WorkspaceID, CardID: f.CardID,
		AttemptID: winner.claim.Attempt.ID, RunnerSourceID: winner.source,
		Stage: "verify", Summary: "ownership verified",
		EventContent:   "external attempt ownership verified",
		IdempotencyKey: "external-progress-1", LeaseDuration: time.Minute,
	})
	if err != nil || !reusedProgress || replayedProgressID != progressID {
		t.Fatalf("progress replay id=%s reused=%v err=%v", replayedProgressID, reusedProgress, err)
	}

	if err := s.CompleteAttempt(
		ctx, f.WorkspaceID, f.CardID, winner.claim.Attempt.ID, winner.source,
		time.Now().UTC(),
	); err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteAttempt(
		ctx, f.WorkspaceID, f.CardID, winner.claim.Attempt.ID, winner.source,
		time.Now().UTC(),
	); err != nil {
		t.Fatalf("completed retry: %v", err)
	}

	var resultCount int
	if err := s.pool.QueryRow(ctx, `
		SELECT count(*)
		FROM events
		WHERE workspace_id=$1 AND card_id=$2
		  AND event_type='result'
	`, f.WorkspaceID, f.CardID).Scan(&resultCount); err != nil {
		t.Fatal(err)
	}
	if resultCount != 0 {
		t.Fatalf("result event count=%d want 0", resultCount)
	}

	otherClaim, err := s.ClaimCardTurnAttempt(
		ctx, f.WorkspaceID, otherCard.ID, oauthA.ID,
		time.Now().UTC(), time.Minute,
	)
	if err != nil {
		t.Fatal(err)
	}
	if otherClaim.Turn.ID != otherTurn.TurnID || otherClaim.Attempt.CardID != otherCard.ID {
		t.Fatalf("other card claim=%+v turn=%+v", otherClaim, otherTurn)
	}
}

func TestExternalOAuthClaimsHumanReplyAndScheduleTurns(t *testing.T) {
	s := requireIntegration(t)
	ctx := context.Background()

	todo := newFixture(t, s, domain.CardKindTodo)
	external, err := s.CreateSource(
		ctx, todo.WorkspaceID, domain.SourceKindOAuthClient, "External Session Agent",
	)
	if err != nil {
		t.Fatal(err)
	}
	humanTurn, err := s.SubmitSessionComment(ctx, SubmitSessionCommentParams{
		WorkspaceID: todo.WorkspaceID, CardID: todo.CardID,
		AuthorSourceID: todo.HumanID, Content: "inspect target A",
		IdempotencyKey: "external-human-turn", DispatchMode: domain.DispatchModeEnqueue,
	})
	if err != nil {
		t.Fatal(err)
	}
	first, err := s.ClaimCardTurnAttempt(
		ctx, todo.WorkspaceID, todo.CardID, external.ID,
		time.Now().UTC(), time.Minute,
	)
	if err != nil {
		t.Fatal(err)
	}
	if first.Turn.ID != humanTurn.TurnID || first.Turn.Source != domain.TurnSourceHuman {
		t.Fatalf("external claim human turn=%+v human=%+v", first, humanTurn)
	}
	for range 2 {
		if err := s.CompleteAttempt(ctx, todo.WorkspaceID, todo.CardID, first.Attempt.ID, external.ID, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
	}
	reply, err := s.ReplySessionAndContinue(ctx, SubmitSessionCommentParams{
		WorkspaceID: todo.WorkspaceID, CardID: todo.CardID,
		AuthorSourceID: todo.HumanID, Content: "use target B",
		IdempotencyKey: "external-human-reply", ReplyToAttemptID: first.Attempt.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	oldAttempt, err := s.GetAttempt(ctx, todo.WorkspaceID, first.Attempt.ID)
	if err != nil {
		t.Fatal(err)
	}
	if oldAttempt.Status != domain.AttemptStatusCompleted {
		t.Fatalf("previous attempt status=%s want completed", oldAttempt.Status)
	}
	continued, err := s.ClaimCardTurnAttempt(
		ctx, todo.WorkspaceID, todo.CardID, external.ID,
		time.Now().UTC(), time.Minute,
	)
	if err != nil {
		t.Fatal(err)
	}
	if continued.Turn.ID != reply.TurnID || continued.Turn.Source != domain.TurnSourceHuman {
		t.Fatalf("external claim reply=%+v reply=%+v", continued, reply)
	}
	if err := s.CompleteAttempt(
		ctx, todo.WorkspaceID, todo.CardID, continued.Attempt.ID, external.ID,
		time.Now().UTC(),
	); err != nil {
		t.Fatal(err)
	}

	ongoing := newFixture(t, s, domain.CardKindOngoing)
	scheduledExternal, err := s.CreateSource(
		ctx, ongoing.WorkspaceID, domain.SourceKindOAuthClient, "External Scheduler Agent",
	)
	if err != nil {
		t.Fatal(err)
	}
	rule := domain.ScheduleRule{
		Frequency: domain.ScheduleDaily, Hour: 8, Minute: 30, Timezone: "UTC",
	}
	schedule, err := s.CreateSchedule(
		ctx, ongoing.WorkspaceID, ongoing.CardID, rule,
		time.Date(2026, 10, 25, 0, 0, 0, 0, time.UTC),
	)
	if err != nil {
		t.Fatal(err)
	}
	occurrence := time.Date(2026, 10, 26, 8, 30, 0, 0, time.UTC)
	scheduled, err := s.CreateScheduleTurn(
		ctx, ongoing.WorkspaceID, schedule.ID, occurrence, "daily external check",
	)
	if err != nil {
		t.Fatal(err)
	}
	scheduledClaim, err := s.ClaimCardTurnAttempt(
		ctx, ongoing.WorkspaceID, ongoing.CardID, scheduledExternal.ID,
		time.Now().UTC(), time.Minute,
	)
	if err != nil {
		t.Fatal(err)
	}
	if scheduledClaim.Turn.ID != scheduled.Turn.ID ||
		scheduledClaim.Turn.Source != domain.TurnSourceSchedule {
		t.Fatalf("external schedule claim=%+v scheduled=%+v", scheduledClaim, scheduled)
	}

	// Test SubmitAgentTurn with DispatchModeInterrupt to supersede active attempt
	interruptingTurn, err := s.SubmitAgentTurn(
		ctx, ongoing.WorkspaceID, ongoing.CardID, scheduledExternal.ID,
		"urgent redirection", "interrupt-turn-1",
		uuid.NullUUID{}, domain.DispatchModeInterrupt, domain.TurnIntentFollowUp,
	)
	if err != nil {
		t.Fatalf("submit interrupting agent turn: %v", err)
	}
	if interruptingTurn.TurnID == uuid.Nil {
		t.Fatalf("expected valid turn ID for interrupting turn")
	}

	supersededAttempt, err := s.GetAttempt(ctx, ongoing.WorkspaceID, scheduledClaim.Attempt.ID)
	if err != nil {
		t.Fatalf("get superseded attempt: %v", err)
	}
	if supersededAttempt.Status != domain.AttemptStatusSuperseded {
		t.Fatalf("expected attempt status to be superseded, got %s", supersededAttempt.Status)
	}
	if supersededAttempt.ErrorSummary != "superseded by interrupting agent turn" {
		t.Fatalf("expected error summary %q, got %q", "superseded by interrupting agent turn", supersededAttempt.ErrorSummary)
	}
}

func TestClaimMetadataAndExternalClaimWorkspaceNotification(t *testing.T) {
	s := requireIntegration(t)
	f := newFixture(t, s, domain.CardKindTodo)
	ctx := context.Background()

	external, err := s.CreateSource(ctx, f.WorkspaceID, domain.SourceKindOAuthClient, "Google Antigravity")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateHumanTurn(
		ctx, f.WorkspaceID, f.CardID, f.HumanID,
		"请推进前端认领效果与认领时间", uuid.NewString(), domain.DispatchModeEnqueue,
	); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var notified []uuid.UUID
	s.SetWorkspaceChangedNotifier(func(wsID uuid.UUID) {
		mu.Lock()
		notified = append(notified, wsID)
		mu.Unlock()
	})
	t.Cleanup(func() {
		s.SetWorkspaceChangedNotifier(nil)
	})

	claimedAt := time.Date(2026, 12, 1, 13, 45, 12, 0, time.UTC)
	claim, err := s.ClaimCardTurnAttempt(
		ctx, f.WorkspaceID, f.CardID, external.ID, claimedAt, 2*time.Minute,
	)
	if err != nil {
		t.Fatalf("claim external attempt: %v", err)
	}
	if claim.Reused {
		t.Fatalf("expected fresh claim, got reused=%v", claim.Reused)
	}

	mu.Lock()
	afterClaimCount := len(notified)
	mu.Unlock()
	if afterClaimCount != 1 || notified[0] != f.WorkspaceID {
		t.Fatalf("workspace notifications after claim = %v, want 1 for %s", notified, f.WorkspaceID)
	}

	// 同一执行方重复认领已处于 running 状态的 Attempt，属于幂等复用，不应重复唤醒工作区 SSE。
	reusedClaim, err := s.ClaimCardTurnAttempt(
		ctx, f.WorkspaceID, f.CardID, external.ID, claimedAt.Add(5*time.Second), 2*time.Minute,
	)
	if err != nil || !reusedClaim.Reused || reusedClaim.Attempt.ID != claim.Attempt.ID {
		t.Fatalf("reused claim = %+v err=%v", reusedClaim, err)
	}
	mu.Lock()
	afterReuseCount := len(notified)
	mu.Unlock()
	if afterReuseCount != 1 {
		t.Fatalf("reused running claim should not re-notify workspace, got %d notifications", afterReuseCount)
	}

	activeSummaries, err := s.ListProjectActiveCardSummaries(ctx, f.WorkspaceID, f.ProjectID, f.HumanID)
	if err != nil {
		t.Fatalf("list active summaries: %v", err)
	}
	var foundActive bool
	for _, row := range activeSummaries {
		if row.ID != f.CardID {
			continue
		}
		foundActive = true
		if !row.CurrentAttemptStatus.Valid || row.CurrentAttemptStatus.String != "running" {
			t.Fatalf("active summary status = %+v, want running", row.CurrentAttemptStatus)
		}
		if !row.CurrentAttemptStartedAt.Valid || !row.CurrentAttemptStartedAt.Time.UTC().Equal(claimedAt) {
			t.Fatalf("active summary started_at = %+v, want %v", row.CurrentAttemptStartedAt, claimedAt)
		}
		if !row.CurrentAttemptRunnerName.Valid || row.CurrentAttemptRunnerName.String != "Google Antigravity" {
			t.Fatalf("active summary runner_name = %+v, want Google Antigravity", row.CurrentAttemptRunnerName)
		}
		if !row.CurrentAttemptRunnerKind.Valid || row.CurrentAttemptRunnerKind.String != string(domain.SourceKindOAuthClient) {
			t.Fatalf("active summary runner_kind = %+v, want oauth_client", row.CurrentAttemptRunnerKind)
		}
	}
	if !foundActive {
		t.Fatalf("card %s not found in active summaries", f.CardID)
	}

	currentView, err := s.CurrentAttemptView(ctx, f.WorkspaceID, f.CardID)
	if err != nil || currentView == nil {
		t.Fatalf("current attempt view = %+v err=%v", currentView, err)
	}
	if currentView.RunnerName != "Google Antigravity" || currentView.RunnerKind != domain.SourceKindOAuthClient {
		t.Fatalf("current attempt runner = %q (%q), want Google Antigravity (oauth_client)", currentView.RunnerName, currentView.RunnerKind)
	}
	if currentView.StartedAt == nil || !currentView.StartedAt.UTC().Equal(claimedAt) {
		t.Fatalf("current attempt started_at = %v, want %v", currentView.StartedAt, claimedAt)
	}

	if err := s.CompleteAttempt(ctx, f.WorkspaceID, f.CardID, claim.Attempt.ID, external.ID, claimedAt.Add(time.Minute)); err != nil {
		t.Fatalf("complete attempt: %v", err)
	}
	afterDoneSummaries, err := s.ListProjectActiveCardSummaries(ctx, f.WorkspaceID, f.ProjectID, f.HumanID)
	if err != nil {
		t.Fatalf("list summaries after complete: %v", err)
	}
	for _, row := range afterDoneSummaries {
		if row.ID != f.CardID {
			continue
		}
		if row.CurrentAttemptStatus.Valid || row.CurrentAttemptStartedAt.Valid || row.CurrentAttemptRunnerName.Valid || row.CurrentAttemptRunnerKind.Valid {
			t.Fatalf("expected claim fields cleared after completion, got status=%+v started=%+v runner=%+v kind=%+v",
				row.CurrentAttemptStatus, row.CurrentAttemptStartedAt, row.CurrentAttemptRunnerName, row.CurrentAttemptRunnerKind)
		}
	}
}
