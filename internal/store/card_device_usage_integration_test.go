package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/uvwt/CycleDock/internal/domain"
)

func TestCardDeviceUsage(t *testing.T) {
	s := requireIntegration(t)
	ctx := context.Background()
	for _, kind := range []domain.CardKind{domain.CardKindTodo, domain.CardKindDiscussion, domain.CardKindOngoing} {
		t.Run(string(kind), func(t *testing.T) {
			f := newFixture(t, s, kind)
			if kind == domain.CardKindDiscussion {
				card, err := s.CreateDiscussion(ctx, f.WorkspaceID, f.ProjectID, f.HumanID)
				if err != nil {
					t.Fatal(err)
				}
				f.CardID = card.ID
			}
			now := time.Now().UTC().Truncate(time.Microsecond)
			manual, err := s.SubmitSessionComment(ctx, SubmitSessionCommentParams{WorkspaceID: f.WorkspaceID, CardID: f.CardID, AuthorSourceID: f.HumanID, Content: "demo", IdempotencyKey: "manual", DispatchMode: domain.DispatchModeEnqueue, DeviceTarget: &DeviceTarget{NodeID: "node_candidate", Name: "Candidate"}})
			if err != nil {
				t.Fatal(err)
			}
			attempt, err := s.ClaimCardTurnAttempt(ctx, f.WorkspaceID, f.CardID, f.AgentID, now, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			page, err := s.ListCardDeviceUsage(ctx, f.WorkspaceID, f.CardID, uuid.NullUUID{}, "")
			if err != nil || page.Items == nil || len(page.Items) != 0 {
				t.Fatalf("candidate produced history: %+v, %v", page, err)
			}
			for i := range 21 {
				node := fmt.Sprintf("node_%d", i%2)
				purpose := ""
				if i == 0 {
					purpose = "  核对服务是否已启动  "
				}
				if err := s.RecordCardDeviceUsage(ctx, f.WorkspaceID, f.CardID, attempt.Attempt.ID, fmt.Sprintf("call-%02d", i), node, node, "succeeded", int64(100+i), now, purpose); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.RecordCardDeviceUsage(ctx, f.WorkspaceID, f.CardID, attempt.Attempt.ID, "call-00", "node_duplicate", "Duplicate", "failed", 0, now, "重复回执不应覆盖已存目的"); err != nil {
				t.Fatal(err)
			}
			page, err = s.ListCardDeviceUsage(ctx, f.WorkspaceID, f.CardID, uuid.NullUUID{}, "")
			if err != nil || len(page.Items) != 20 || page.NextCursor == "" {
				t.Fatalf("first page: %+v, %v", page, err)
			}
			for _, item := range page.Items {
				if item.TurnID != manual.TurnID || item.TurnNumber != 1 || item.AttemptNumber != 1 || item.Source != domain.TurnSourceHuman || item.ScheduleID != nil {
					t.Fatalf("wrong attribution: %+v", item)
				}
				if item.DurationMS < 0 || item.AttemptStatus == "" {
					t.Fatalf("missing device evidence: %+v", item)
				}
			}
			for _, item := range page.Items {
				// 没有写目的的旧记录保持空串，不事后猜测。
				if item.Purpose != "" {
					t.Fatalf("unexpected purpose on rows without one: %+v", item)
				}
			}
			older, err := s.ListCardDeviceUsage(ctx, f.WorkspaceID, f.CardID, uuid.NullUUID{}, page.NextCursor)
			if err != nil || len(older.Items) != 1 || older.NextCursor != "" || older.Items[0].DeviceNodeID != "node_0" || older.Items[0].Status != "succeeded" {
				t.Fatalf("second page: %+v, %v", older, err)
			}
			if older.Items[0].Purpose != "核对服务是否已启动" {
				t.Fatalf("purpose not persisted: %+v", older.Items[0])
			}
			if _, err := s.ListCardDeviceUsage(ctx, uuid.New(), f.CardID, uuid.NullUUID{}, ""); !errors.Is(err, domain.ErrNotFound) {
				t.Fatalf("workspace isolation: %v", err)
			}
			if kind != domain.CardKindOngoing {
				return
			}
			if err := s.CompleteAttempt(ctx, f.WorkspaceID, f.CardID, attempt.Attempt.ID, f.AgentID, now); err != nil {
				t.Fatal(err)
			}
			rule := domain.ScheduleRule{Frequency: domain.ScheduleDaily, Hour: 9, Timezone: "Asia/Shanghai"}
			schedule, err := s.CreateSchedule(ctx, f.WorkspaceID, f.CardID, rule, now)
			if err != nil {
				t.Fatal(err)
			}
			rule.Hour++
			other, err := s.CreateSchedule(ctx, f.WorkspaceID, f.CardID, rule, now)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.pool.Exec(ctx, `UPDATE card_schedules SET next_trigger_at=$2 WHERE id=$1`, schedule.ID, now.Add(-time.Minute)); err != nil {
				t.Fatal(err)
			}
			if _, created, err := s.ProcessDueScheduleTurn(ctx, f.WorkspaceID, schedule.ID, now); err != nil || !created {
				t.Fatalf("schedule: %v %v", created, err)
			}
			scheduled, err := s.ClaimCardTurnAttempt(ctx, f.WorkspaceID, f.CardID, f.AgentID, now, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.RecordCardDeviceUsage(ctx, f.WorkspaceID, f.CardID, scheduled.Attempt.ID, "call", "node_0", "Previously used device", "failed", 2500, now.Add(time.Second), "确认上次失败原因"); err != nil {
				t.Fatal(err)
			}
			page, err = s.ListCardDeviceUsage(ctx, f.WorkspaceID, f.CardID, uuid.NullUUID{UUID: schedule.ID, Valid: true}, "")
			if err != nil || len(page.Items) != 1 || page.Items[0].TurnID != scheduled.Turn.ID || page.Items[0].TurnNumber != 2 || page.Items[0].ScheduledFor == nil || page.Items[0].Status != "failed" {
				t.Fatalf("schedule history: %+v, %v", page, err)
			}
			if page.Items[0].DurationMS != 2500 || page.Items[0].Purpose != "确认上次失败原因" {
				t.Fatalf("schedule duration/purpose: %+v", page.Items[0])
			}
			page, err = s.ListCardDeviceUsage(ctx, f.WorkspaceID, f.CardID, uuid.NullUUID{UUID: other.ID, Valid: true}, "")
			if err != nil || len(page.Items) != 0 {
				t.Fatalf("unrelated schedule: %+v, %v", page, err)
			}
		})
	}
}
