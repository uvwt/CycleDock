package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/agentdata"
	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/sqldb"
	"github.com/uvwt/CycleDock/internal/store/db"
)

// CardAttachmentMeta 表示卡片本身（如新建待办时）附带的附件元数据（图片或纯文本/日志/代码）。
// 仅暴露轻量元数据与鉴权访问 URL，绝不包含原始二进制或 base64。
type CardAttachmentMeta struct {
	ID              uuid.UUID `json:"id"`
	WorkspaceID     uuid.UUID `json:"workspace_id"`
	CardID          uuid.UUID `json:"card_id"`
	URL             string    `json:"url"`
	Kind            string    `json:"kind"`
	FileName        string    `json:"file_name,omitempty"`
	MimeType        string    `json:"mime_type"`
	SizeBytes       int64     `json:"size_bytes"`
	StoredSizeBytes int64     `json:"stored_size_bytes,omitempty"`
	LineCount       int       `json:"line_count,omitempty"`
	Width           int       `json:"width"`
	Height          int       `json:"height"`
	Status          string    `json:"status"` // active | expired | purged
	CreatedAt       time.Time `json:"created_at"`
	ExpiresAt       time.Time `json:"expires_at"`
}

// CreateTodoCardWithAttachments 在单个事务内创建待办卡片，并对传入的 attachmentIDs
// 加行锁校验（归属当前 workspace、未过期/未清理、未绑定到其他卡片），
// 随后绑定 workspace_attachments.card_id 并按顺序写入 card_attachments。
func (s *Store) CreateTodoCardWithAttachments(
	ctx context.Context,
	workspaceID, projectID, sourceID uuid.UUID,
	title, description string,
	sourceDiscussionID uuid.NullUUID,
	requiredConfirmations int32,
	attachmentIDs []uuid.UUID,
) (db.Card, []CardAttachmentMeta, error) {
	return s.CreateTodoCardWithAttachmentsAndOptions(
		ctx, workspaceID, projectID, sourceID,
		title, description, sourceDiscussionID, requiredConfirmations,
		attachmentIDs, false,
	)
}

// CreateTodoCardOptions 描述带附件、启动选项与内置 Cycle Agent 开关的待办创建参数。
type CreateTodoCardOptions struct {
	WorkspaceID           uuid.UUID
	ProjectID             uuid.UUID
	SourceID              uuid.UUID
	Title                 string
	Description           string
	SourceDiscussionID    uuid.NullUUID
	RequiredConfirmations int32
	AttachmentIDs         []uuid.UUID
	AutoStart             bool
	// BuiltInAgentEnabled 控制该待办是否允许内置 Cycle Agent 认领；nil 默认开启。
	BuiltInAgentEnabled *bool
}

// CreateTodoCardWithAttachmentsAndOptions 在单个事务内创建待办卡片，绑定附件，并在 autoStart=true 时立即写入首轮系统执行 Turn。
func (s *Store) CreateTodoCardWithAttachmentsAndOptions(
	ctx context.Context,
	workspaceID, projectID, sourceID uuid.UUID,
	title, description string,
	sourceDiscussionID uuid.NullUUID,
	requiredConfirmations int32,
	attachmentIDs []uuid.UUID,
	autoStart bool,
) (db.Card, []CardAttachmentMeta, error) {
	return s.CreateTodoCardWithDetails(ctx, CreateTodoCardOptions{
		WorkspaceID:           workspaceID,
		ProjectID:             projectID,
		SourceID:              sourceID,
		Title:                 title,
		Description:           description,
		SourceDiscussionID:    sourceDiscussionID,
		RequiredConfirmations: requiredConfirmations,
		AttachmentIDs:         attachmentIDs,
		AutoStart:             autoStart,
	})
}

// CreateTodoCardWithDetails 在单个事务内创建待办卡片，绑定附件、卡片级内置 Agent 开关与可选首轮 Turn。
func (s *Store) CreateTodoCardWithDetails(
	ctx context.Context,
	opts CreateTodoCardOptions,
) (db.Card, []CardAttachmentMeta, error) {
	requiredConfirmations := opts.RequiredConfirmations
	if requiredConfirmations <= 0 {
		requiredConfirmations = 1
	}
	title, _ := agentdata.NormalizeText(strings.TrimSpace(opts.Title))
	description, _ := agentdata.NormalizeText(strings.TrimSpace(opts.Description))
	normalizedIDs, err := normalizeCommentAttachmentIDs(opts.AttachmentIDs)
	if err != nil {
		return db.Card{}, nil, err
	}
	builtInEnabled := true
	if opts.BuiltInAgentEnabled != nil {
		builtInEnabled = *opts.BuiltInAgentEnabled
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return db.Card{}, nil, err
	}
	defer tx.Rollback(ctx)

	q := db.New(tx)
	card, err := q.CreateCard(ctx, db.CreateCardParams{
		ID:                    uuid.New(),
		WorkspaceID:           opts.WorkspaceID,
		ProjectID:             opts.ProjectID,
		Kind:                  string(domain.CardKindTodo),
		Title:                 title,
		Description:           description,
		TodoState:             sqldb.Text{String: string(domain.TodoStateTodo), Valid: true},
		SourceDiscussionID:    opts.SourceDiscussionID,
		RequiredConfirmations: requiredConfirmations,
		CreatedBySourceID:     opts.SourceID,
		BuiltinAgentEnabled:   builtInEnabled,
	})
	if err != nil {
		return db.Card{}, nil, mapConstraintError(err)
	}

	var metas []CardAttachmentMeta
	if len(normalizedIDs) > 0 {
		// 复用评论附件同一套行锁校验与 card_id 绑定逻辑，保证所有校验口径一致。
		if _, err := resolveAndBindCommentAttachmentsTx(ctx, tx, opts.WorkspaceID, card.ID, normalizedIDs); err != nil {
			return db.Card{}, nil, err
		}
		for position, attachmentID := range normalizedIDs {
			if _, err := tx.Exec(ctx, `
				INSERT INTO card_attachments (workspace_id, card_id, attachment_id, position)
				VALUES ($1, $2, $3, $4)
			`, opts.WorkspaceID, card.ID, attachmentID, position); err != nil {
				return db.Card{}, nil, fmt.Errorf("bind card attachment: %w", err)
			}
		}
		metas, err = listCardAttachmentsTx(ctx, tx, opts.WorkspaceID, card.ID)
		if err != nil {
			return db.Card{}, nil, err
		}
	}

	if opts.AutoStart {
		initialTurnContent := buildInitialWorkTurnContent(title, description)
		turnRequestHash := stableRequestHash(
			"manual_todo_initial_turn",
			opts.WorkspaceID.String(),
			card.ID.String(),
			opts.SourceID.String(),
			initialTurnContent,
		)
		if _, err := insertTurn(ctx, tx, insertTurnParams{
			WorkspaceID:       opts.WorkspaceID,
			CardID:            card.ID,
			Source:            domain.TurnSourceSystem,
			Content:           initialTurnContent,
			CreatedBySourceID: uuid.NullUUID{UUID: opts.SourceID, Valid: true},
			DispatchMode:      domain.DispatchModeEnqueue,
			IdempotencyKey:    "manual-todo-start:" + card.ID.String(),
			RequestHash:       turnRequestHash,
		}); err != nil {
			return db.Card{}, nil, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return db.Card{}, nil, err
	}
	s.notifyWorkspaceChanged(opts.WorkspaceID)
	if opts.AutoStart && builtInEnabled {
		s.notifyWorkReady()
	}
	return card, metas, nil
}

// ListCardAttachments 查询卡片本身附带的有序图片元数据，并结合当前时间计算实时状态（active/expired/purged）。
func (s *Store) ListCardAttachments(
	ctx context.Context,
	workspaceID, cardID uuid.UUID,
) ([]CardAttachmentMeta, error) {
	return listCardAttachmentsTx(ctx, s.pool, workspaceID, cardID)
}

type cardAttachmentQueryer interface {
	Query(ctx context.Context, sql string, args ...any) (*sqldb.Rows, error)
}

func listCardAttachmentsTx(
	ctx context.Context,
	q cardAttachmentQueryer,
	workspaceID, cardID uuid.UUID,
) ([]CardAttachmentMeta, error) {
	rows, err := q.Query(ctx, `
		SELECT
			wa.id,
			wa.workspace_id,
			ca.card_id,
			wa.kind,
			wa.file_name,
			wa.mime_type,
			wa.size_bytes,
			wa.stored_size_bytes,
			wa.line_count,
			wa.width,
			wa.height,
			wa.created_at,
			wa.expires_at,
			wa.purged_at
		FROM card_attachments ca
		JOIN workspace_attachments wa
		  ON wa.workspace_id = ca.workspace_id
		 AND wa.id = ca.attachment_id
		WHERE ca.workspace_id = $1
		  AND ca.card_id = $2
		ORDER BY ca.position ASC, ca.created_at ASC, wa.id ASC
	`, workspaceID, cardID)
	if err != nil {
		return nil, fmt.Errorf("list card attachments: %w", err)
	}
	defer rows.Close()

	now := time.Now().UTC()
	out := make([]CardAttachmentMeta, 0)
	for rows.Next() {
		var item CardAttachmentMeta
		var purgedAt *time.Time
		if err := rows.Scan(
			&item.ID,
			&item.WorkspaceID,
			&item.CardID,
			&item.Kind,
			&item.FileName,
			&item.MimeType,
			&item.SizeBytes,
			&item.StoredSizeBytes,
			&item.LineCount,
			&item.Width,
			&item.Height,
			&item.CreatedAt,
			&item.ExpiresAt,
			&purgedAt,
		); err != nil {
			return nil, fmt.Errorf("scan card attachment: %w", err)
		}
		item.URL = fmt.Sprintf("/api/v1/workspaces/%s/attachments/%s", item.WorkspaceID.String(), item.ID.String())
		switch {
		case purgedAt != nil:
			item.Status = "purged"
		case !item.ExpiresAt.After(now):
			item.Status = "expired"
		default:
			item.Status = "active"
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// AttachmentStatuses 批量查询同工作区内指定附件 ID 的实时状态（active / expired / purged），
// 供时间线消息展示精准渲染过期占位，避免客户端对已清理文本附件发起无效下载。
func (s *Store) AttachmentStatuses(
	ctx context.Context,
	workspaceID uuid.UUID,
	ids []uuid.UUID,
) (map[uuid.UUID]string, error) {
	out := make(map[uuid.UUID]string, len(ids))
	if workspaceID == uuid.Nil || len(ids) == 0 {
		return out, nil
	}
	args := []any{workspaceID}
	inClause := sqldb.AppendInPlaceholders(&args, ids)
	rows, err := s.pool.Query(ctx, fmt.Sprintf(`
		SELECT id, expires_at, purged_at
		FROM workspace_attachments
		WHERE workspace_id = $1
		  AND id IN (%s)
	`, inClause), args...)
	if err != nil {
		return nil, fmt.Errorf("load attachment statuses: %w", err)
	}
	defer rows.Close()

	now := time.Now().UTC()
	for rows.Next() {
		var id uuid.UUID
		var expiresAt time.Time
		var purgedAt *time.Time
		if err := rows.Scan(&id, &expiresAt, &purgedAt); err != nil {
			return nil, fmt.Errorf("scan attachment status: %w", err)
		}
		switch {
		case purgedAt != nil:
			out[id] = "purged"
		case !expiresAt.After(now):
			out[id] = "expired"
		default:
			out[id] = "active"
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
