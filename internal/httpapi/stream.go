package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/uvwt/CycleDock/internal/realtime"
	"github.com/uvwt/CycleDock/internal/sqldb"
)

// streamCard is authenticated by requireHuman before upgrading to a long-lived response.
// PostgreSQL remains the durable event source even when an in-memory stream is interrupted.
func (api *API) streamCard(w http.ResponseWriter, r *http.Request) {
	cardID, ok := parseUUIDParam(w, r, "cardID")
	if !ok {
		return
	}
	identity := identityFromRequest(r)
	if _, err := api.store.GetCard(r.Context(), identity.WorkspaceID, cardID); err != nil {
		api.handleError(w, err)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "stream_unsupported", "stream unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	send := func(event realtime.Event, seq int64) bool {
		data, err := realtime.Encode(event)
		if err != nil {
			return false
		}
		if seq > 0 {
			if _, err = fmt.Fprintf(w, "id: %d\n", seq); err != nil {
				return false
			}
		}
		if _, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event.Type, data); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}
	var sub realtime.Subscriber
	var snapshot *realtime.Event
	var wsSub realtime.WorkspaceSubscriber
	var streamEvents <-chan realtime.Event
	var wsWake <-chan struct{}
	if api.live != nil {
		sub, snapshot = api.live.Subscribe(cardID)
		defer sub.Close()
		streamEvents = sub.Events
		wsSub = api.live.SubscribeWorkspace(identity.WorkspaceID)
		defer wsSub.Close()
		wsWake = wsSub.Events
	}
	if snapshot != nil {
		if !send(*snapshot, 0) {
			return
		}
	}
	// 浏览器重新连接时重新读取 REST；这里的事件仅用于即时提示刷新。
	var lastSequence int64
	if err := api.pool.QueryRow(r.Context(), `SELECT COALESCE(MAX(sequence),0) FROM events WHERE workspace_id=$1 AND card_id=$2`, identity.WorkspaceID, cardID).Scan(&lastSequence); err != nil {
		return
	}
	// 立即提交响应头，避免空闲 Card 的浏览器必须等到 20 秒心跳才触发 onopen。
	if _, err := fmt.Fprint(w, ": connected\n\n"); err != nil {
		return
	}
	flusher.Flush()
	// 有内存实时 Hub 唤醒时兜底轮询拉长到 30s，仅防跨实例写入漏信号；无 Hub 时保持 2s 兼容单测。
	fallbackInterval := 2 * time.Second
	if wsWake != nil {
		fallbackInterval = 30 * time.Second
	}
	tick := time.NewTicker(fallbackInterval)
	defer tick.Stop()
	heartbeat := time.NewTicker(20 * time.Second)
	defer heartbeat.Stop()
	// Session is checked at connection time. Force a fresh authenticated handshake periodically
	// so revoked or expired sessions never retain indefinite realtime access.
	expire := time.NewTimer(15 * time.Minute)
	defer expire.Stop()
	ctx := r.Context()
	lastStage := ""
	// 建连立刻对账一次。内存快照可能已被清理，不能干等轮询间隔才把已落库的新消息和终态发给浏览器。
	if err := api.streamPoll(ctx, identity.WorkspaceID, cardID, &lastSequence, &lastStage, send); err != nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-expire.C:
			return
		case event, ok := <-streamEvents:
			if !ok {
				return
			}
			if !send(event, 0) {
				return
			}
		case _, ok := <-wsWake:
			if !ok {
				wsWake = nil
				continue
			}
			// 工作区有持久变更时立即对账本卡片的新事件与 Attempt 状态，避免 30s 兜底延迟。
			if err := api.streamPoll(ctx, identity.WorkspaceID, cardID, &lastSequence, &lastStage, send); err != nil {
				return
			}
		case <-tick.C:
			if err := api.streamPoll(ctx, identity.WorkspaceID, cardID, &lastSequence, &lastStage, send); err != nil {
				return
			}
		case <-heartbeat.C:
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (api *API) streamPoll(ctx context.Context, workspaceID, cardID uuid.UUID, lastSeq *int64, lastStage *string, send func(realtime.Event, int64) bool) error {
	var latest int64
	if err := api.pool.QueryRow(ctx, `SELECT COALESCE(MAX(sequence),0) FROM events WHERE workspace_id=$1 AND card_id=$2`, workspaceID, cardID).Scan(&latest); err != nil {
		return err
	}
	if latest > *lastSeq {
		*lastSeq = latest
		if !send(realtime.Event{Type: "event.created"}, latest) {
			return context.Canceled
		}
	}
	var attemptID, attemptStatus, stage string
	err := api.pool.QueryRow(ctx, `
 SELECT id::text,status,current_stage
 FROM turn_attempts WHERE workspace_id=$1 AND card_id=$2
 ORDER BY created_at DESC LIMIT 1
 `, workspaceID, cardID).Scan(&attemptID, &attemptStatus, &stage)
	if errors.Is(err, sqldb.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	key := attemptID + ":" + attemptStatus + ":" + stage
	if key == *lastStage {
		return nil
	}
	*lastStage = key
	// 跨实例 Run 状态变化也须能让客户端收口；实时 token 本身由执行实例发送。
	eventType := "attempt.stage"
	switch attemptStatus {
	case "completed", "superseded", "cancelled", "expired":
		eventType = "attempt.finished"
	case "failed":
		eventType = "attempt.failed"
	case "queued":
		stage = "排队中"
	case "running":
		if stage == "" {
			stage = "正在执行"
		}
	}
	if !send(realtime.Event{Type: eventType, AttemptID: attemptID, Stage: stage}, 0) {
		return context.Canceled
	}
	return nil
}
