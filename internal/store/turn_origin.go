package store

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/agentdata"
	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/sqldb"
)

const (
	reviewInstruction = "请向用户总结结果。这是完成回调，不要自动重开。\n如果这次回执后还有后续安排（例如等待外部结果、安排合入或需要用户决定），请在最终回复的 reply_message 里带上可选 followup 字段交代状态、下一步和等待项；没有后续安排时可写 state=needs_user（等用户决定），带可核实证据的结案用 state=settled。"
	checkInstruction  = "请先核实实际进展，再用自然的中文在主聊天向用户说明现状，并在最终 reply_message 里带上可选 followup 字段交代：state=settled（已完结，必须提供可核实证据 evidence）、state=waiting（等待外部结果，waiting_for 必填，同时用 cycledock_watch_event 登记事件与超时，或用 check_after_minutes 指定复查时间）、state=in_progress（稍后继续处理，next_step 必填）或 state=needs_user（需要用户决定，next_step 必填）。"
	noticeInstruction = "请用自然的一句中文向用户说明现在卡在哪一步、需要用户确认什么，然后结束本轮。不要展示内部字段，也不要重复提醒用户。"
)

// TurnOrigin 是时间线与追踪共用的只读投影，不包含请求键、运行时提示或会话事件。
type TurnOrigin struct {
	Source    domain.TurnSource `json:"source"`
	CreatedAt time.Time         `json:"created_at"`
	Kind      string            `json:"kind,omitempty"`
	CardID    string            `json:"card_id,omitempty"`
	CardTitle string            `json:"card_title,omitempty"`
	Content   string            `json:"content,omitempty"`
	Filtered  bool              `json:"filtered,omitempty"`
}

// 只读当前卡已进入执行的轮次；按页批量解析，不逐气泡回查，也不读关联卡的会话。
func (s *Store) TurnOrigins(ctx context.Context, workspaceID, cardID uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]*TurnOrigin, error) {
	result := make(map[uuid.UUID]*TurnOrigin)
	if len(ids) == 0 {
		return result, nil
	}
	args := []any{workspaceID, cardID}
	in := sqldb.AppendInPlaceholders(&args, ids)
	rows, err := s.pool.Query(ctx, `
  SELECT t.id, t.source, t.created_at, t.created_by_source_id,
         COALESCE(t.idempotency_key,''), COALESCE(t.request_hash,''),
         CASE WHEN t.source='system' THEN t.content ELSE '' END
  FROM card_turns t
  WHERE t.workspace_id=$1 AND t.card_id=$2 AND t.id IN (`+in+`)
    AND t.cancelled_at IS NULL AND EXISTS (
     SELECT 1 FROM turn_attempts a WHERE a.workspace_id=t.workspace_id AND a.card_id=t.card_id AND a.turn_id=t.id
    )`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	targets := make(map[uuid.UUID][]*TurnOrigin)
	for rows.Next() {
		var id uuid.UUID
		var actor uuid.NullUUID
		var key, hash, content string
		var origin TurnOrigin
		if err := rows.Scan(&id, &origin.Source, &origin.CreatedAt, &actor, &key, &hash, &content); err != nil {
			return nil, err
		}
		switch origin.Source {
		case domain.TurnSourceHuman, domain.TurnSourceSchedule:
		case domain.TurnSourceTrigger:
			switch {
			case strings.HasPrefix(key, "watcher-wakeup:"):
				origin.Kind = "wakeup"
			case strings.HasPrefix(key, "watcher-timeout:"):
				origin.Kind = "timeout"
			case strings.HasPrefix(key, "watcher:"), strings.HasPrefix(key, "trigger:"):
				origin.Kind = "webhook"
			}
		case domain.TurnSourceSystem:
			// 系统来源也可能是外部委派。仅匹配写入方的键、请求摘要和固定格式才允许展示原文。
			if actor.Valid {
				facts := callbackFacts(workspaceID, cardID, actor.UUID, key, hash, content)
				target := facts.target
				if target != uuid.Nil && target != cardID {
					origin.Kind = facts.kind
					origin.Content = safeTriggerText(facts.text)
					origin.Filtered = origin.Content != content
					targets[target] = append(targets[target], &origin)
				}
			}
		default:
			continue
		}
		result[id] = &origin
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if len(targets) == 0 {
		return result, nil
	}
	cardIDs := make([]uuid.UUID, 0, len(targets))
	for id := range targets {
		cardIDs = append(cardIDs, id)
	}
	args = []any{workspaceID}
	in = sqldb.AppendInPlaceholders(&args, cardIDs)
	cards, err := s.pool.Query(ctx, `SELECT id,title FROM cards WHERE workspace_id=$1 AND id IN (`+in+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer cards.Close()
	for cards.Next() {
		var id uuid.UUID
		var title string
		if err := cards.Scan(&id, &title); err != nil {
			return nil, err
		}
		for _, o := range targets[id] {
			o.CardID = id.String()
			o.CardTitle = safeTriggerText(title)
		}
		delete(targets, id)
	}
	// 已删除或跨工作区的关联对象不再回显其快照。
	for _, missing := range targets {
		for _, o := range missing {
			o.Kind = ""
			o.Content = ""
			o.Filtered = false
		}
	}
	return result, cards.Err()
}

var (
	followupHeader   = regexp.MustCompile(`^\[(后续跟进核查|后续跟进待人工确认)\] [^\n]*?（card_id=([0-9a-f-]{36})）[^\n]*\nfollowup_id=([0-9a-f-]{36})\nround=[0-9]+\n`)
	sensitiveTrigger = regexp.MustCompile(`(?i)(?:authorization|bearer\s|cookie|password|passwd|secret|credential|api[-_ ]?key|token["' ]*[:=：]|private[-_ ]?key|sk-[a-z0-9_-]{8,}|gh[pousr]_|github_pat_|eyJ[\w-]+\.|://[^/\s]+:[^/\s]+@|[?&](?:sig|key|signature)=|密码|密钥|令牌|验证码|<think|<system|system[_ ]?prompt|chain.of.thought|思维链|系统提示词|reply_message|cycledock_)`)
)

func safeTriggerText(text string) string {
	if sensitiveTrigger.MatchString(text) {
		return agentdata.Redacted
	}
	return text
}

type callbackSnapshot struct {
	target                  uuid.UUID
	kind, text, instruction string
}

// 触发事实之后可能追加给 Agent 的内部操作规则（历史轮次已落库、新轮次执行时补回），
// 不同版本文案略有出入，因此按规则起始句识别并整段裁掉，只保留事实行本身。
var internalInstructionLeads = []string{
	"请先核实实际进展",
	"请向用户总结结果。这是完成回调",
	"请用自然的一句中文向用户说明",
}

func trimInternalInstruction(content string) string {
	cut := len(content)
	for _, lead := range internalInstructionLeads {
		if i := strings.Index(content, "\n"+lead); i >= 0 && i < cut {
			cut = i
		}
	}
	return content[:cut]
}

// 摘要依据写入方的命名空间及本卡身份重算，不信任外部 Turn 传入的同名幂等键。
func callbackFacts(ws, card, actor uuid.UUID, key, hash, content string) callbackSnapshot {
	if strings.HasPrefix(key, "card-followup:") {
		if hash != stableRequestHash("card_followup", ws.String(), card.String(), actor.String(), key, content) {
			return callbackSnapshot{}
		}
		m := followupHeader.FindStringSubmatch(content)
		if m == nil {
			return callbackSnapshot{}
		}
		id, err := uuid.Parse(m[2])
		if err != nil {
			return callbackSnapshot{}
		}
		prefix := "card-followup:" + m[3] + ":"
		switch {
		case m[1] == "后续跟进核查" && strings.HasPrefix(key, prefix+"check:"):
			return callbackSnapshot{id, "followup", trimInternalInstruction(content), checkInstruction}
		case m[1] == "后续跟进待人工确认" && key == prefix+"notice":
			return callbackSnapshot{id, "notice", trimInternalInstruction(content), noticeInstruction}
		}
		return callbackSnapshot{}
	}
	if !strings.HasPrefix(key, supervisorCallbackKeyPrefix) || !strings.HasPrefix(content, "子任务终态回调：") {
		return callbackSnapshot{}
	}
	raw, suffix, _ := strings.Cut(strings.TrimPrefix(key, supervisorCallbackKeyPrefix), ":")
	id, err := uuid.Parse(raw)
	if err != nil || hash != stableRequestHash("supervisor_callback", ws.String(), card.String(), actor.String(), raw, content) {
		return callbackSnapshot{}
	}
	if strings.HasPrefix(suffix, "review:"+raw) {
		end := "（" + raw + "）已进入 Review。\ncard_id=" + raw + "\nkind=todo\noutcome=review"
		// 兼容历史 Review：触发事实到 outcome 为止，其后的操作规则不属于展示内容。
		pos := strings.LastIndex(content, end)
		if pos < 0 {
			return callbackSnapshot{}
		}
		return callbackSnapshot{id, "review", content[:pos+len(end)], reviewInstruction}
	}
	// 故障日志可能夹带凭据或内部模板，仅保留 error_summary 之前的结构化事实。
	attempt, err := uuid.Parse(strings.TrimPrefix(suffix, "attempt:"))
	if err != nil || key != SupervisorFailureCallbackKey(id, attempt) {
		return callbackSnapshot{}
	}
	facts, _, ok := strings.Cut(content, "\nerror_summary=")
	if !ok || !strings.Contains(facts, "\ncard_id="+raw+"\n") || !strings.Contains(facts, "\nattempt_id="+attempt.String()+"\n") {
		return callbackSnapshot{}
	}
	for _, status := range []string{"failed", "expired"} {
		if strings.Contains(facts, "\noutcome="+status+"\n") {
			return callbackSnapshot{id, status, facts, ""}
		}
	}
	return callbackSnapshot{}
}
