package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/uvwt/CycleDock/internal/mcpclient"
	"github.com/uvwt/CycleDock/internal/store"
)

func (r *Runner) deviceUsageRecorder(card store.AgentCardContext, names map[string]string) func(context.Context, *mcpclient.CommandReceipt, string) {
	return func(ctx context.Context, receipt *mcpclient.CommandReceipt, purpose string) {
		observedAt := time.Now().UTC()
		status := "failed"
		if receipt.Succeeded {
			status = "succeeded"
		}
		// 保留已收到的执行回执，即使原轮次刚被打断；不修改会话或卡片状态。
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		key := sha256.Sum256([]byte(receipt.NodeID + "\x00" + receipt.SessionID))
		if err := r.store.RecordCardDeviceUsage(ctx, card.WorkspaceID, card.CardID, card.AttemptID,
			hex.EncodeToString(key[:]), receipt.NodeID, names[receipt.NodeID], status, receipt.DurationMS, observedAt, purpose); err != nil {
			r.logger.Warn("Could not store device execution receipt", "attempt_id", card.AttemptID)
		}
	}
}
