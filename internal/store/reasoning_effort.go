package store

// 会话级思考强度覆盖（卡片 = 持久 Agent Session）。
//
// 设计要点：
//   - 覆盖只存在卡片上，不写回工作区全局模型路由配置，因此不会串到别的卡片或定时任务；
//   - 每次发言在入队那一刻就把当时的强度定格写进 card_turns.reasoning_effort，
//     之后的改档、排队、重试都只认入队时的值；
//   - 空字符串表示“跟随路由默认”，不是“强制 medium”之类的隐含默认。

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/modelclient"
	"github.com/uvwt/CycleDock/internal/sqldb"
)

// ResolveCardReasoningEffort 解析某张卡片即将发请求时应该使用的强度：
// 显式传入的覆盖优先，其次卡片会话级覆盖，都没有则返回空字符串（跟随路由默认）。
func ResolveCardReasoningEffort(cardEffort string, requested *string) (string, error) {
	if requested != nil {
		raw := *requested
		if level := modelclient.CanonicalReasoningLevel(raw); level != "" {
			return level, nil
		}
		if raw != "" {
			return "", fmt.Errorf("%w: unknown reasoning effort %q", domain.ErrConflict, raw)
		}
		return "", nil
	}
	return modelclient.CanonicalReasoningLevel(cardEffort), nil
}

// resolveTurnReasoningEffortTx 在写入 Turn 的同一事务里解析并定格强度，
// 保证“入队时定档”和“消息落库”不会出现两次读取之间的漂移。
func resolveTurnReasoningEffortTx(
	ctx context.Context,
	tx *sqldb.Tx,
	workspaceID, cardID uuid.UUID,
	requested *string,
) (string, error) {
	if requested != nil {
		return ResolveCardReasoningEffort("", requested)
	}
	var cardEffort string
	err := tx.QueryRow(ctx, `
		SELECT COALESCE(preferred_reasoning_effort, '')
		FROM cards
		WHERE workspace_id=$1 AND id=$2
	`, workspaceID, cardID).Scan(&cardEffort)
	if errors.Is(err, sqldb.ErrNoRows) {
		return "", domain.ErrNotFound
	}
	if err != nil {
		return "", err
	}
	return modelclient.CanonicalReasoningLevel(cardEffort), nil
}
