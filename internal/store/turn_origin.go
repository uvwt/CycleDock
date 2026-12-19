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
	// Summary 表示 content 是按既有字段重算的可读摘要，不是触发原文本身。
	Summary bool `json:"summary,omitempty"`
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
	triggerRefs := make([]triggerOriginRef, 0)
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
			// 人类发言与定时执行不补摘要：正文留空，避免把用户输入或内部模版当作触发事实。
		case domain.TurnSourceTrigger:
			// 事件类轮次的正文是外部信封或内部提示，只能按写入方规则重算一句可读摘要。
			origin.Kind = triggerOriginKind(key)
			if origin.Kind != "" {
				triggerRefs = append(triggerRefs, triggerOriginRef{origin: &origin, key: key})
			}
		case domain.TurnSourceSystem:
			// 系统来源也可能是外部委派。仅匹配写入方的键、请求摘要和固定格式才允许展示原文。
			if actor.Valid {
				kind, text, target, ok := systemTriggerFacts(workspaceID, cardID, actor.UUID, key, hash, content)
				if ok {
					origin.Kind = kind
					origin.Content = text
					origin.Filtered = origin.Content != content
					// 跟催来源卡恰好就是本卡时仍展示类别与事实，只是不再给本卡加一条自我链接。
					if target != cardID {
						targets[target] = append(targets[target], &origin)
					}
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
	if len(targets) > 0 {
		if err := s.attachCardTitles(ctx, workspaceID, targets); err != nil {
			return nil, err
		}
	}
	if len(triggerRefs) > 0 {
		if err := s.attachTriggerSummaries(ctx, workspaceID, cardID, triggerRefs); err != nil {
			return nil, err
		}
	}
	return result, nil
}

// attachCardTitles 批量补齐系统触发的关联任务标题；已删除或跨工作区的关联对象不再回显其快照。
func (s *Store) attachCardTitles(ctx context.Context, workspaceID uuid.UUID, targets map[uuid.UUID][]*TurnOrigin) error {
	cardIDs := make([]uuid.UUID, 0, len(targets))
	for id := range targets {
		cardIDs = append(cardIDs, id)
	}
	args := []any{workspaceID}
	in := sqldb.AppendInPlaceholders(&args, cardIDs)
	rows, err := s.pool.Query(ctx, `SELECT id,title FROM cards WHERE workspace_id=$1 AND id IN (`+in+`)`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var title string
		if err := rows.Scan(&id, &title); err != nil {
			return err
		}
		for _, o := range targets[id] {
			o.CardID = id.String()
			o.CardTitle = safeTriggerText(title)
		}
		delete(targets, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	for _, missing := range targets {
		for _, o := range missing {
			o.Kind = ""
			o.Content = ""
			o.Filtered = false
		}
	}
	return nil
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

const (
	watcherWakeupPrefix  = "watcher-wakeup:"
	watcherTimeoutPrefix = "watcher-timeout:"
	watcherEventPrefix   = "watcher:"
	eventTriggerPrefix   = "trigger:"
	// 事件摘要只做一句短描述，超长一律截断，避免把外部载荷整段搬进界面。
	maxTriggerSummaryRunes = 200
)

// 事件类来源的类别只看写入方的幂等键命名空间，不解析任何外部正文。
func triggerOriginKind(key string) string {
	switch {
	case strings.HasPrefix(key, watcherWakeupPrefix):
		return "wakeup"
	case strings.HasPrefix(key, watcherTimeoutPrefix):
		return "timeout"
	case strings.HasPrefix(key, watcherEventPrefix), strings.HasPrefix(key, eventTriggerPrefix):
		return "webhook"
	}
	return ""
}

// 系统触发的分类同样以写入方键、请求摘要和固定格式为准；
// 关联卡恰好是本卡时也保留类别与裁剪后的事实，只由调用方决定是否再加关联链接。
func systemTriggerFacts(ws, card, actor uuid.UUID, key, hash, content string) (kind, text string, target uuid.UUID, ok bool) {
	facts := callbackFacts(ws, card, actor, key, hash, content)
	if facts.kind == "" || facts.target == uuid.Nil {
		return "", "", uuid.Nil, false
	}
	return facts.kind, safeTriggerText(facts.text), facts.target, true
}

type triggerOriginRef struct {
	origin *TurnOrigin
	key    string
}

type triggerWatcherFacts struct {
	matchKey string
	note     string
}

type triggerDeliveryFacts struct {
	triggerID   string
	deliveryID  string
	provider    string
	eventType   string
	eventAction string
	payload     string
}

// parseTriggerKey 只从已落库的幂等键里取标识，不解析正文。
func parseTriggerKey(key string) (watcherID uuid.UUID, triggerID, deliveryID string) {
	parseUUID := func(raw string) uuid.UUID {
		id, err := uuid.Parse(strings.TrimSpace(raw))
		if err != nil {
			return uuid.Nil
		}
		return id
	}
	switch {
	case strings.HasPrefix(key, watcherWakeupPrefix):
		return parseUUID(strings.TrimPrefix(key, watcherWakeupPrefix)), "", ""
	case strings.HasPrefix(key, watcherTimeoutPrefix):
		return parseUUID(strings.TrimPrefix(key, watcherTimeoutPrefix)), "", ""
	case strings.HasPrefix(key, watcherEventPrefix):
		rawWatcher, delivery, _ := strings.Cut(strings.TrimPrefix(key, watcherEventPrefix), ":")
		return parseUUID(rawWatcher), "", strings.TrimSpace(delivery)
	case strings.HasPrefix(key, eventTriggerPrefix):
		rawTrigger, delivery, _ := strings.Cut(strings.TrimPrefix(key, eventTriggerPrefix), ":")
		return uuid.Nil, strings.TrimSpace(rawTrigger), strings.TrimSpace(delivery)
	}
	return uuid.Nil, "", ""
}

// attachTriggerSummaries 只读本卡自己的 watcher 与工作区内已落库的投递记录，重算一句可读摘要：
// Webhook 原始载荷、密钥、令牌与内部提示都不进入展示文本，取不到就不填 content。
func (s *Store) attachTriggerSummaries(ctx context.Context, workspaceID, cardID uuid.UUID, refs []triggerOriginRef) error {
	watcherIDs := make([]uuid.UUID, 0, len(refs))
	deliveryIDs := make([]string, 0, len(refs))
	seenWatcher := make(map[uuid.UUID]bool)
	seenDelivery := make(map[string]bool)
	for _, ref := range refs {
		watcherID, _, deliveryID := parseTriggerKey(ref.key)
		if watcherID != uuid.Nil && !seenWatcher[watcherID] {
			seenWatcher[watcherID] = true
			watcherIDs = append(watcherIDs, watcherID)
		}
		if deliveryID != "" && !seenDelivery[deliveryID] {
			seenDelivery[deliveryID] = true
			deliveryIDs = append(deliveryIDs, deliveryID)
		}
	}

	watchers := make(map[uuid.UUID]triggerWatcherFacts, len(watcherIDs))
	if len(watcherIDs) > 0 {
		args := []any{workspaceID, cardID}
		in := sqldb.AppendInPlaceholders(&args, watcherIDs)
		rows, err := s.pool.Query(ctx, `
  SELECT id, COALESCE(match_key,''), COALESCE(note,'')
  FROM card_watchers
  WHERE workspace_id=$1 AND card_id=$2 AND id IN (`+in+`)`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			var facts triggerWatcherFacts
			if err := rows.Scan(&id, &facts.matchKey, &facts.note); err != nil {
				return err
			}
			watchers[id] = facts
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()
	}

	deliveries := make(map[string]triggerDeliveryFacts, len(deliveryIDs))
	if len(deliveryIDs) > 0 {
		args := []any{workspaceID}
		in := sqldb.AppendInPlaceholders(&args, deliveryIDs)
		rows, err := s.pool.Query(ctx, `
  SELECT trigger_id, delivery_id, provider,
         COALESCE(event_type,''), COALESCE(event_action,''), COALESCE(payload_summary,'')
  FROM trigger_deliveries
  WHERE workspace_id=$1 AND delivery_id IN (`+in+`)`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var facts triggerDeliveryFacts
			if err := rows.Scan(&facts.triggerID, &facts.deliveryID, &facts.provider,
				&facts.eventType, &facts.eventAction, &facts.payload); err != nil {
				return err
			}
			deliveries[triggerDeliveryKey(facts.triggerID, facts.deliveryID)] = facts
			if _, found := deliveries[facts.deliveryID]; !found {
				deliveries[facts.deliveryID] = facts
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()
	}

	for _, ref := range refs {
		watcherID, triggerID, deliveryID := parseTriggerKey(ref.key)
		watcher := watchers[watcherID]
		delivery, found := deliveries[triggerDeliveryKey(triggerID, deliveryID)]
		if !found {
			delivery, found = deliveries[deliveryID]
		}
		if !found {
			delivery = triggerDeliveryFacts{}
		}
		text := composeTriggerText(ref.origin.Kind, watcher, delivery, found)
		if text == "" {
			continue
		}
		ref.origin.Content = safeTriggerText(text)
		ref.origin.Summary = true
	}
	return nil
}

func triggerDeliveryKey(triggerID, deliveryID string) string {
	if triggerID == "" || deliveryID == "" {
		return ""
	}
	return triggerID + "|" + deliveryID
}

// composeTriggerText 把已有的 watcher 字段与投递记录拼成一句可读描述；没有可用字段就返回空。
func composeTriggerText(kind string, watcher triggerWatcherFacts, delivery triggerDeliveryFacts, hasDelivery bool) string {
	switch kind {
	case "wakeup":
		if note := strings.TrimSpace(watcher.note); note != "" {
			return "延时自唤醒：" + note
		}
		return ""
	case "timeout":
		parts := make([]string, 0, 2)
		if matched := humanizeMatchKey(watcher.matchKey); matched != "" {
			parts = append(parts, matched)
		}
		if note := strings.TrimSpace(watcher.note); note != "" {
			parts = append(parts, "等待事项："+note)
		}
		if len(parts) == 0 {
			return ""
		}
		return "等待事件超时：" + strings.Join(parts, "；")
	case "webhook":
		parts := make([]string, 0, 2)
		if hasDelivery {
			if label := triggerEventLabel(delivery); label != "" {
				parts = append(parts, label)
			}
		} else if matched := humanizeMatchKey(watcher.matchKey); matched != "" {
			parts = append(parts, matched)
		}
		if hasDelivery {
			if summary := truncateTriggerSummary(delivery.payload, maxTriggerSummaryRunes); summary != "" {
				parts = append(parts, summary)
			}
		}
		if note := strings.TrimSpace(watcher.note); note != "" {
			parts = append(parts, "等待事项："+note)
		}
		if len(parts) == 0 {
			return ""
		}
		return strings.Join(parts, "；")
	}
	return ""
}

func triggerEventLabel(delivery triggerDeliveryFacts) string {
	eventType := strings.TrimSpace(delivery.eventType)
	if eventType == "" {
		return ""
	}
	label := triggerProviderLabel(delivery.provider) + " 事件：" + eventType
	if action := strings.TrimSpace(delivery.eventAction); action != "" {
		label += "/" + action
	}
	return label
}

func triggerProviderLabel(provider string) string {
	switch provider {
	case "github":
		return "GitHub"
	case "circleci":
		return "CircleCI"
	}
	return "Webhook"
}

// humanizeMatchKey 把归一化匹配键翻成短描述（例如 github:owner/repo:pr:176:ci_completed）；
// 识别不了的结构原样返回，交给 safeTriggerText 过滤，不猜内容。
func humanizeMatchKey(key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	parts := strings.Split(key, ":")
	if len(parts) < 3 {
		return key
	}
	provider, scope := parts[0], parts[1]
	var subject string
	switch parts[2] {
	case "pr":
		if len(parts) >= 4 {
			subject = "PR #" + parts[3]
			if len(parts) >= 5 {
				subject += " " + triggerActionLabel(parts[4])
			}
		}
	case "sha":
		if len(parts) >= 4 {
			subject = "提交 " + parts[3]
		}
		if len(parts) >= 5 {
			subject += " " + triggerActionLabel(parts[4])
		}
	case "branch":
		if len(parts) >= 4 {
			subject = "分支 " + parts[3]
		}
		if len(parts) >= 5 {
			subject += " " + triggerActionLabel(parts[4])
		}
	case "issue":
		if len(parts) >= 4 {
			subject = "Issue #" + parts[3]
		}
		if len(parts) >= 5 {
			subject += " " + triggerActionLabel(parts[4])
		}
	case "workflow", "job":
		if len(parts) >= 4 {
			subject = parts[2] + " " + parts[3]
		}
		if len(parts) >= 5 {
			subject += " " + triggerActionLabel(parts[4])
		}
	case "workflow_run", "check_suite", "issues":
		subject = parts[2]
		if len(parts) >= 4 {
			subject += " " + triggerActionLabel(parts[3])
		}
	}
	if subject == "" {
		return key
	}
	return strings.TrimSpace(triggerProviderLabel(provider) + " " + scope + " " + subject)
}

func triggerActionLabel(action string) string {
	switch action {
	case "ci_completed":
		return "CI 完成"
	case "job_completed":
		return "job 完成"
	case "merged":
		return "已合并"
	case "completed":
		return "已完成"
	}
	return action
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
