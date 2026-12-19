package store

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/sqldb"
)

type CardDeviceUsage struct {
	DeviceName    string            `json:"device_name"`
	DeviceNodeID  string            `json:"device_node_id"`
	ObservedAt    time.Time         `json:"observed_at"`
	Status        string            `json:"status"`
	DurationMS    int64             `json:"duration_ms"`
	Purpose       string            `json:"purpose,omitempty"`
	AttemptStatus string            `json:"attempt_status"`
	ErrorSummary  string            `json:"error_summary,omitempty"`
	TurnID        uuid.UUID         `json:"turn_id"`
	TurnNumber    int64             `json:"turn_number"`
	AttemptNumber int               `json:"attempt_number"`
	Source        domain.TurnSource `json:"source"`
	ScheduleID    *uuid.UUID        `json:"schedule_id,omitempty"`
	ScheduledFor  *time.Time        `json:"scheduled_for,omitempty"`
}

type CardDeviceUsagePage struct {
	Items      []CardDeviceUsage `json:"items"`
	NextCursor string            `json:"next_cursor,omitempty"`
}

var ErrInvalidDeviceUsageCursor = errors.New("invalid device usage cursor")

const deviceUsageReasonLimit = 120

// deviceUsagePurposeLimit 是模型写下的「这一步为什么做」的字符上限。
const deviceUsagePurposeLimit = 160

// deviceUsagePurposeLine 把目的收成一行并按上限截断；空串表示模型没写目的。
func deviceUsagePurposeLine(raw string) string {
	line := strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
	runes := []rune(line)
	if len(runes) > deviceUsagePurposeLimit {
		line = strings.TrimSpace(string(runes[:deviceUsagePurposeLimit-1])) + "…"
	}
	return line
}

// deviceUsageErrorLine 只取已存错误摘要的第一行并截断，避免把堆栈或多行日志带到界面。
func deviceUsageErrorLine(summary string) string {
	line := strings.TrimSpace(summary)
	if index := strings.IndexAny(line, "\r\n"); index >= 0 {
		line = strings.TrimSpace(line[:index])
	}
	line = strings.TrimSpace(strings.Join(strings.Fields(line), " "))
	runes := []rune(line)
	if len(runes) > deviceUsageReasonLimit {
		line = strings.TrimSpace(string(runes[:deviceUsageReasonLimit])) + "…"
	}
	return line
}

type deviceUsageCursor struct {
	At      int64
	Attempt uuid.UUID
	Call    string
}

func (s *Store) RecordCardDeviceUsage(ctx context.Context, workspaceID, cardID, attemptID uuid.UUID, callID, nodeID, name, status string, durationMS int64, observedAt time.Time, purpose string) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO card_device_usage
		(workspace_id, card_id, attempt_id, call_id, device_node_id, device_name, status, duration_ms, observed_at_us, purpose)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (workspace_id, card_id, attempt_id, call_id) DO NOTHING`,
		workspaceID, cardID, attemptID, callID, nodeID, name, status, durationMS, observedAt.UnixMicro(), deviceUsagePurposeLine(purpose))
	return err
}

func (s *Store) ListCardDeviceUsage(ctx context.Context, workspaceID, cardID uuid.UUID, scheduleID uuid.NullUUID, cursor string) (CardDeviceUsagePage, error) {
	if _, err := s.GetCard(ctx, workspaceID, cardID); err != nil {
		return CardDeviceUsagePage{}, err
	}
	var before deviceUsageCursor
	if cursor != "" {
		if len(cursor) > 512 {
			return CardDeviceUsagePage{}, ErrInvalidDeviceUsageCursor
		}
		raw, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil || json.Unmarshal(raw, &before) != nil || before.At <= 0 || before.Attempt == uuid.Nil || before.Call == "" {
			return CardDeviceUsagePage{}, ErrInvalidDeviceUsageCursor
		}
	}
	const pageSize = 20
	// 排程归属只取 Turn 的原始记录，不从当前启用的排程反推。
	rows, err := s.pool.Query(ctx, `SELECT u.device_name, u.device_node_id, u.status, u.duration_ms, u.purpose,
		a.status, a.error_summary,
		u.observed_at_us, u.attempt_id, u.call_id, t.id, a.attempt_number, t.source,
		t.schedule_id, t.scheduled_for,
		(SELECT count(*) + 1 FROM card_turns earlier WHERE earlier.workspace_id=t.workspace_id
		 AND earlier.card_id=t.card_id AND earlier.cancelled_at IS NULL AND earlier.sequence<t.sequence)
		FROM card_device_usage u
		JOIN turn_attempts a ON (a.workspace_id, a.card_id, a.id)=(u.workspace_id, u.card_id, u.attempt_id)
		JOIN card_turns t ON (t.workspace_id, t.card_id, t.id)=(a.workspace_id, a.card_id, a.turn_id)
		WHERE u.workspace_id=$1 AND u.card_id=$2
		AND (NOT $3 OR (u.observed_at_us, u.attempt_id, u.call_id)<($4, $5, $6))
		AND (NOT $7 OR (t.source='schedule' AND t.schedule_id=$8))
		ORDER BY u.observed_at_us DESC, u.attempt_id DESC, u.call_id DESC LIMIT $9`,
		workspaceID, cardID, cursor != "", before.At, before.Attempt, before.Call, scheduleID.Valid, scheduleID.UUID, pageSize+1)
	if err != nil {
		return CardDeviceUsagePage{}, err
	}
	defer rows.Close()
	page := CardDeviceUsagePage{Items: make([]CardDeviceUsage, 0, pageSize)}
	var last deviceUsageCursor
	for rows.Next() {
		if len(page.Items) == pageSize {
			raw, err := json.Marshal(last)
			if err != nil {
				return CardDeviceUsagePage{}, err
			}
			page.NextCursor = base64.RawURLEncoding.EncodeToString(raw)
			break
		}
		var item CardDeviceUsage
		var schedule uuid.NullUUID
		var scheduledFor sqldb.Timestamptz
		if err := rows.Scan(&item.DeviceName, &item.DeviceNodeID, &item.Status, &item.DurationMS, &item.Purpose,
			&item.AttemptStatus, &item.ErrorSummary,
			&last.At, &last.Attempt, &last.Call, &item.TurnID, &item.AttemptNumber, &item.Source,
			&schedule, &scheduledFor, &item.TurnNumber); err != nil {
			return CardDeviceUsagePage{}, err
		}
		item.ErrorSummary = deviceUsageErrorLine(item.ErrorSummary)
		item.Purpose = deviceUsagePurposeLine(item.Purpose)
		item.ObservedAt = time.UnixMicro(last.At).UTC()
		if item.Source == domain.TurnSourceSchedule {
			if schedule.Valid {
				item.ScheduleID = &schedule.UUID
			}
			if scheduledFor.Valid {
				item.ScheduledFor = &scheduledFor.Time
			}
		}
		page.Items = append(page.Items, item)
	}
	return page, rows.Err()
}
