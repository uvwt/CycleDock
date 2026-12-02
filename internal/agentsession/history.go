package agentsession

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/adk/v2/session"

	"github.com/uvwt/CycleDock/internal/sqldb"
)

const (
	maxHistoryQueryChars = 240
	maxHistoryHitChars   = 6000
)

type HistoryHit struct {
	EventID      string
	InvocationID string
	OccurredAt   time.Time
	Author       string
	Content      string
}

func (s *PostgresService) SearchHistory(
	ctx context.Context,
	workspaceID, cardID uuid.UUID,
	query string,
	limit int,
) ([]HistoryHit, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("session service is not initialized")
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, fmt.Errorf("history query is required")
	}
	if len([]rune(query)) > maxHistoryQueryChars {
		return nil, fmt.Errorf("history query exceeds %d characters", maxHistoryQueryChars)
	}
	if limit <= 0 {
		limit = 8
	}
	if limit > 12 {
		limit = 12
	}

	appName, userID, sessionID := Identity(workspaceID, cardID)
	var (
		rows *sqldb.Rows
		err  error
	)
	if s.db.IsPostgres() {
		rows, err = s.db.Query(ctx, `
			SELECT id, invocation_id, occurred_at, event
			FROM agent_session_events
			WHERE app_name=$1 AND user_id=$2 AND session_id=$3
			  AND strpos(lower(event::text), lower($4)) > 0
			ORDER BY occurred_at DESC, sequence DESC
			LIMIT $5
		`, appName, userID, sessionID, query, limit*4)
	} else {
		rows, err = s.db.Query(ctx, `
			SELECT id, invocation_id, occurred_at, event
			FROM agent_session_events
			WHERE app_name=$1 AND user_id=$2 AND session_id=$3
			  AND instr(lower(event), lower($4)) > 0
			ORDER BY occurred_at DESC, sequence DESC
			LIMIT $5
		`, appName, userID, sessionID, query, limit*4)
	}
	if err != nil {
		return nil, fmt.Errorf("search session history: %w", err)
	}
	defer rows.Close()

	hits := make([]HistoryHit, 0, limit)
	for rows.Next() {
		var eventID, invocationID string
		var occurredAt time.Time
		var raw []byte
		if err := rows.Scan(&eventID, &invocationID, &occurredAt, &raw); err != nil {
			return nil, fmt.Errorf("scan session history: %w", err)
		}
		var event session.Event
		if err := json.Unmarshal(raw, &event); err != nil {
			return nil, fmt.Errorf("decode session history event %q: %w", eventID, err)
		}
		// Compaction summaries are prompt machinery, not the exact historical
		// evidence this tool is for. Raw events remain in PostgreSQL and are
		// preferred even after ADK stops including them in the normal prompt.
		if event.Actions.Compaction != nil {
			continue
		}
		rendered := renderHistoryEvent(&event)
		if rendered == "" {
			continue
		}
		hits = append(hits, HistoryHit{
			EventID: eventID, InvocationID: invocationID, OccurredAt: occurredAt,
			Author: event.Author, Content: rendered,
		})
		if len(hits) == limit {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("search session history: %w", err)
	}
	return hits, nil
}

// FullSessionQuery 描述底层执行轮次的查询、过滤与向前游标分页条件。
type FullSessionQuery struct {
	Limit          int
	BeforeSequence int64
	InvocationID   string
}

// FullSessionPage 返回一次底层执行轮次查询结果及向前翻页状态。
type FullSessionPage struct {
	Rounds             []SessionRound
	HasMore            bool
	NextBeforeSequence int64
}

// SessionRound 表示底层持久化会话中的一条执行事件（正文、工具调用与工具结果）。
// CycleDock 按架构约束不持久化模型思考过程（chain-of-thought）。
type SessionRound struct {
	Sequence     int64            `json:"sequence"`
	EventID      string           `json:"event_id"`
	InvocationID string           `json:"invocation_id,omitempty"`
	OccurredAt   time.Time        `json:"occurred_at"`
	Author       string           `json:"author"`
	Role         string           `json:"role,omitempty"`
	Text         string           `json:"text,omitempty"`
	ToolCalls    []map[string]any `json:"tool_calls,omitempty"`
	ToolResults  []map[string]any `json:"tool_results,omitempty"`
}

// InspectFullSession 按 sequence 倒序分页加载卡片的持久化执行事件，
// 返回按时间正序排列的正文、工具调用与工具结果（不含未落库的 chain-of-thought）。
func (s *Service) InspectFullSession(
	ctx context.Context,
	workspaceID, cardID uuid.UUID,
	query FullSessionQuery,
) (FullSessionPage, error) {
	if s == nil || s.db == nil {
		return FullSessionPage{}, fmt.Errorf("session service is not initialized")
	}
	if query.BeforeSequence < 0 {
		return FullSessionPage{}, fmt.Errorf("before_sequence must be positive")
	}
	appName, userID, sessionID := Identity(workspaceID, cardID)
	limit := query.Limit
	if limit <= 0 {
		limit = 50
	} else if limit > 200 {
		limit = 200
	}

	// 在 SQL 层直接排除 compaction 摘要事件，使 LIMIT (limit+1) 能准确判定是否还有更早轮次。
	compactionFilter := `coalesce(json_type(event, '$.actions.compaction'), '') <> 'object'`
	if s.db.IsPostgres() {
		compactionFilter = `coalesce(jsonb_typeof(event -> 'actions' -> 'compaction'), '') <> 'object'`
	}

	sqlQuery := `
		SELECT sequence, id, invocation_id, occurred_at, event
		FROM agent_session_events
		WHERE app_name=$1 AND user_id=$2 AND session_id=$3
		  AND ` + compactionFilter
	args := []any{appName, userID, sessionID}
	if query.BeforeSequence > 0 {
		args = append(args, query.BeforeSequence)
		sqlQuery += fmt.Sprintf(" AND sequence < $%d", len(args))
	}
	if invID := strings.TrimSpace(query.InvocationID); invID != "" {
		args = append(args, invID)
		sqlQuery += fmt.Sprintf(" AND invocation_id = $%d", len(args))
	}
	args = append(args, limit+1)
	sqlQuery += fmt.Sprintf(" ORDER BY sequence DESC LIMIT $%d", len(args))

	rows, err := s.db.Query(ctx, sqlQuery, args...)
	if err != nil {
		return FullSessionPage{}, fmt.Errorf("inspect full session events: %w", err)
	}
	defer rows.Close()

	reverse := make([]SessionRound, 0, limit)
	hasMore := false
	for rows.Next() {
		var sequence int64
		var eventID, invocationID string
		var occurredAt time.Time
		var raw []byte
		if err := rows.Scan(&sequence, &eventID, &invocationID, &occurredAt, &raw); err != nil {
			return FullSessionPage{}, fmt.Errorf("scan session history: %w", err)
		}
		var event session.Event
		if err := json.Unmarshal(raw, &event); err != nil {
			return FullSessionPage{}, fmt.Errorf("decode session history event %q: %w", eventID, err)
		}
		if event.Actions.Compaction != nil {
			continue
		}
		if len(reverse) >= limit {
			hasMore = true
			break
		}

		round := SessionRound{
			Sequence:     sequence,
			EventID:      eventID,
			InvocationID: invocationID,
			OccurredAt:   occurredAt.UTC(),
			Author:       event.Author,
		}
		if event.Content != nil {
			round.Role = event.Content.Role
			var texts []string
			for _, part := range event.Content.Parts {
				// CycleDock 不落库思考过程；此处保留兜底跳过以防历史或合成测试事件混入 Thought。
				if part == nil || part.Thought {
					continue
				}
				if strings.TrimSpace(part.Text) != "" {
					texts = append(texts, part.Text)
				}
				if part.FunctionCall != nil {
					round.ToolCalls = append(round.ToolCalls, map[string]any{
						"id":   part.FunctionCall.ID,
						"name": part.FunctionCall.Name,
						"args": part.FunctionCall.Args,
					})
				}
				if part.FunctionResponse != nil {
					resp := part.FunctionResponse.Response
					if _, hasInline := resp["inline_images"]; hasInline {
						sanitized := make(map[string]any, len(resp))
						for k, v := range resp {
							if k != "inline_images" {
								sanitized[k] = v
							}
						}
						sanitized["inline_images"] = "[image payload omitted in history]"
						resp = sanitized
					}
					round.ToolResults = append(round.ToolResults, map[string]any{
						"id":       part.FunctionResponse.ID,
						"name":     part.FunctionResponse.Name,
						"response": resp,
					})
				}
				if part.InlineData != nil {
					texts = append(texts, fmt.Sprintf("[inline media: mimeType=%s, bytes=%d]", part.InlineData.MIMEType, len(part.InlineData.Data)))
				}
				if part.FileData != nil {
					texts = append(texts, fmt.Sprintf("[file media: mimeType=%s]", part.FileData.MIMEType))
				}
			}
			if len(texts) > 0 {
				round.Text = strings.Join(texts, "\n")
			}
		}
		reverse = append(reverse, round)
	}
	if err := rows.Err(); err != nil {
		return FullSessionPage{}, fmt.Errorf("inspect session events: %w", err)
	}
	slices.Reverse(reverse)
	page := FullSessionPage{
		Rounds:  reverse,
		HasMore: hasMore,
	}
	if hasMore && len(reverse) > 0 {
		page.NextBeforeSequence = reverse[0].Sequence
	}
	return page, nil
}

func renderHistoryEvent(event *session.Event) string {
	if event == nil || event.Content == nil {
		return ""
	}
	var lines []string
	for _, part := range event.Content.Parts {
		if part == nil || part.Thought {
			continue
		}
		if text := strings.TrimSpace(part.Text); text != "" {
			lines = append(lines, text)
		}
		if part.FunctionCall != nil {
			args, _ := json.Marshal(part.FunctionCall.Args)
			lines = append(lines, fmt.Sprintf(
				"tool call %s(%s)", part.FunctionCall.Name, args,
			))
		}
		if part.FunctionResponse != nil {
			resp := part.FunctionResponse.Response
			if _, hasInline := resp["inline_images"]; hasInline {
				sanitized := make(map[string]any, len(resp))
				for k, v := range resp {
					if k != "inline_images" {
						sanitized[k] = v
					}
				}
				sanitized["inline_images"] = "[image payload omitted in history]"
				resp = sanitized
			}
			response, _ := json.Marshal(resp)
			lines = append(lines, fmt.Sprintf(
				"tool response %s: %s", part.FunctionResponse.Name, response,
			))
		}
		if part.InlineData != nil {
			lines = append(lines, fmt.Sprintf("[inline media: mimeType=%s, bytes=%d]", part.InlineData.MIMEType, len(part.InlineData.Data)))
		}
		if part.FileData != nil {
			lines = append(lines, fmt.Sprintf("[file media: mimeType=%s]", part.FileData.MIMEType))
		}
	}
	rendered := strings.Join(lines, "\n")
	runes := []rune(rendered)
	if len(runes) > maxHistoryHitChars {
		rendered = string(runes[:maxHistoryHitChars]) + "…"
	}
	return rendered
}
