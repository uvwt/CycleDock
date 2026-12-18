package overview

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/store"
)

func newCard(kind, state, title string) store.OverviewCard {
	return store.OverviewCard{
		ID:        uuid.New(),
		Kind:      kind,
		State:     state,
		Title:     title,
		UpdatedAt: time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC),
	}
}

func newSource(cards ...store.OverviewCard) store.ProjectOverviewSource {
	return store.ProjectOverviewSource{
		WorkspaceID: uuid.New(),
		ProjectID:   uuid.New(),
		ProjectName: "项目",
		Cards:       cards,
	}
}

// withCards 在同一项目下替换卡片集合，用于验证仅因卡片事实变化导致的指纹差异。
func withCards(base store.ProjectOverviewSource, cards ...store.OverviewCard) store.ProjectOverviewSource {
	next := base
	next.Cards = cards
	return next
}

func TestBuildFactsCoversAlertApprovalReviewAndSkipsTerminal(t *testing.T) {
	critical := newCard("ongoing", "active", "磁盘巡检")
	critical.Health = "critical"
	warning := newCard("ongoing", "active", "备份巡检")
	warning.Health = "warning"
	acked := newCard("ongoing", "active", "已确认巡检")
	acked.Health = "critical"
	acked.CheckinAcked = true
	healthy := newCard("ongoing", "active", "正常巡检")
	healthy.Health = "healthy"
	approval := newCard("todo", "working", "部署任务")
	approval.PendingApprovals = 2
	review := newCard("todo", "review", "验收任务")
	done := newCard("todo", "done", "已完成任务")
	archived := newCard("discussion", "archived", "归档讨论")
	pausedAlert := newCard("ongoing", "paused", "已暂停但异常")
	pausedAlert.Health = "warning"
	disabled := newCard("ongoing", "active", "关闭巡检")
	disabled.Health = "critical"
	disabled.CheckinDisabled = true

	source := newSource(critical, warning, acked, healthy, approval, review, done, archived, pausedAlert, disabled)
	facts := BuildFacts(source)

	keys := make([]string, 0, len(facts))
	for _, fact := range facts {
		keys = append(keys, fact.Key)
	}
	head := []string{
		"ongoing_alert:critical:" + critical.ID.String(),
		"pending_approval:pending:" + approval.ID.String(),
		"review_waiting:review:" + review.ID.String(),
	}
	if len(keys) != 5 || strings.Join(keys[:3], ",") != strings.Join(head, ",") {
		t.Fatalf("fact priority order mismatch:\n got %v\nwant prefix %v", keys, head)
	}
	tail := map[string]bool{keys[3]: true, keys[4]: true}
	if !tail["ongoing_alert:warning:"+warning.ID.String()] || !tail["ongoing_alert:warning:"+pausedAlert.ID.String()] {
		t.Fatalf("warning facts missing: %v", keys)
	}
	for _, key := range keys {
		if strings.Contains(key, acked.ID.String()) || strings.Contains(key, healthy.ID.String()) ||
			strings.Contains(key, done.ID.String()) || strings.Contains(key, archived.ID.String()) ||
			strings.Contains(key, disabled.ID.String()) {
			t.Fatalf("unexpected fact %s", key)
		}
	}
}

func TestFingerprintIgnoresRepeatedHealthyCheckinsButTracksChanges(t *testing.T) {
	card := newCard("ongoing", "active", "磁盘巡检")
	card.Health = "healthy"
	source := newSource(card)
	first := FingerprintSource(source)

	// 再次正常巡检：健康度与消息都没变，指纹应保持稳定，避免模型空转。
	if FingerprintSource(withCards(source, card)) != first {
		t.Fatal("fingerprint changed on unchanged healthy checkin")
	}

	msgCard := card
	msgCard.LatestMessageSeq = 7
	msgCard.Messages = []store.OverviewMessage{{
		EventID: uuid.New(), Sequence: 7, AuthorKind: "human", Content: "磁盘快满了", CreatedAt: card.UpdatedAt,
	}}
	if FingerprintSource(withCards(source, msgCard)) == first {
		t.Fatal("fingerprint did not change after new visible message")
	}

	warnCard := card
	warnCard.Health = "warning"
	if FingerprintSource(withCards(source, warnCard)) == first {
		t.Fatal("fingerprint did not change after health change")
	}
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(data)
}

func snapshotFor(t *testing.T, source store.ProjectOverviewSource, summary string, stored Stored, generatedAt time.Time) store.ProjectOverviewSnapshot {
	t.Helper()
	return store.ProjectOverviewSnapshot{
		Exists:              true,
		ComputedFingerprint: FingerprintSource(source),
		Summary:             summary,
		ItemsJSON:           mustJSON(t, stored.Items),
		RoutineJSON:         mustJSON(t, stored.RoutineNotes),
		GeneratedAt:         generatedAt,
	}
}

func TestRenderMergesAISnapshotAndKeepsProgramFacts(t *testing.T) {
	alert := newCard("ongoing", "active", "磁盘巡检")
	alert.Health = "critical"
	approval := newCard("todo", "working", "部署任务")
	approval.PendingApprovals = 1
	discussion := newCard("discussion", "active", "发布讨论")
	discussion.LatestMessageSeq = 4
	discussion.Messages = []store.OverviewMessage{{
		EventID: uuid.New(), Sequence: 4, AuthorKind: "human", Content: "这个方案什么时候能上？",
	}}
	healthy := newCard("ongoing", "active", "备份巡检")
	healthy.Health = "healthy"
	done := newCard("todo", "done", "已完成任务")
	source := newSource(alert, approval, discussion, healthy, done)
	facts := BuildFacts(source)

	stored := Stored{
		Summary: "磁盘空间告急，另有审批等你放行。",
		Items: []StoredItem{
			{Key: "fact:ongoing_alert:critical:" + alert.ID.String(), FactKey: "ongoing_alert:critical:" + alert.ID.String(), CardID: alert.ID.String(), Title: "磁盘只剩 3%", NextStep: "先确认写入是否已暂停"},
			{Key: "fact:review_waiting:review:" + approval.ID.String(), FactKey: "review_waiting:review:" + approval.ID.String(), CardID: approval.ID.String(), Title: "AI 幻觉条目", NextStep: "不应出现"},
			{Key: "message:" + discussion.ID.String(), CardID: discussion.ID.String(), Title: "发布方案等待你回复", NextStep: "确认上线时间"},
			{Key: "message:" + done.ID.String(), CardID: done.ID.String(), Title: "已完成卡片不应出现", NextStep: "无"},
		},
		RoutineNotes: []StoredRoutineNote{{CardID: discussion.ID.String(), Note: "讨论进展"}},
	}
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	snapshot := snapshotFor(t, source, stored.Summary, stored, now.Add(-time.Minute))

	view := Render(source, snapshot, true, now)
	if view.State != StateReady || view.SummarySource != "ai" || view.Summary != stored.Summary {
		t.Fatalf("unexpected state/summary: %+v", view)
	}
	if view.GeneratedAt == nil || !view.GeneratedAt.Equal(snapshot.GeneratedAt) {
		t.Fatalf("generated_at missing: %+v", view.GeneratedAt)
	}
	if len(view.Items) != 3 {
		t.Fatalf("expected 3 items, got %d: %+v", len(view.Items), view.Items)
	}
	// 排序：巡检异常 > 待审批 > 需回复，与更新时间无关。
	if view.Items[0].CardID != alert.ID.String() || !view.Items[0].AIRefined || view.Items[0].Title != "磁盘只剩 3%" {
		t.Fatalf("first item should be AI-refined alert: %+v", view.Items[0])
	}
	if view.Items[1].CardID != approval.ID.String() || view.Items[1].Status != StatusPending || view.Items[1].AIRefined {
		t.Fatalf("second item should be program approval with default next step: %+v", view.Items[1])
	}
	if view.Items[1].NextStep != DefaultNextStep(StatusPending) {
		t.Fatalf("approval next step should fall back to default: %q", view.Items[1].NextStep)
	}
	if view.Items[2].CardID != discussion.ID.String() || view.Items[2].Category != CategoryMessage {
		t.Fatalf("third item should be AI message suggestion: %+v", view.Items[2])
	}
	if view.Items[2].MessageEventID != discussion.Messages[0].EventID.String() {
		t.Fatalf("message item must point at real visible event: %+v", view.Items[2])
	}
	if len(view.Routine.HealthyOngoings) != 1 || view.Routine.HealthyOngoings[0].CardID != healthy.ID.String() {
		t.Fatalf("healthy ongoing should be folded: %+v", view.Routine)
	}
	_ = facts
}

func TestRenderDropsResolvedItemsAndKeepsUnresolvedAcrossHealthyCheckins(t *testing.T) {
	alert := newCard("ongoing", "active", "磁盘巡检")
	alert.Health = "critical"
	healthy := newCard("ongoing", "active", "正常巡检")
	healthy.Health = "healthy"
	source := newSource(alert, healthy)
	facts := BuildFacts(source)
	stored := Stored{
		Summary: "磁盘异常待处理。",
		Items: []StoredItem{{
			Key: "fact:" + facts[0].Key, FactKey: facts[0].Key, CardID: alert.ID.String(),
			Title: "磁盘只剩 3%", NextStep: "确认写入是否暂停",
		}},
	}
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	snapshot := snapshotFor(t, source, stored.Summary, stored, now)

	// 例行正常巡检继续运行（健康度仍 healthy、消息序号不变）→ 指纹不变，待处理项保留。
	stableSource := withCards(source, alert, healthy)
	if FingerprintSource(stableSource) != FingerprintSource(source) {
		t.Fatal("repeated healthy checkin must not change fingerprint")
	}
	view := Render(stableSource, snapshot, true, now.Add(time.Hour))
	if view.State != StateReady || len(view.Items) != 1 || view.Items[0].Title != "磁盘只剩 3%" {
		t.Fatalf("unresolved item should survive repeated healthy checkins: %+v", view)
	}

	// 巡检恢复健康后，异常事项消失，只留在折叠区。
	recovered := newSource(alert, healthy)
	recovered.Cards[0].Health = "healthy"
	resolved := Render(recovered, snapshot, true, now.Add(2*time.Hour))
	if len(resolved.Items) != 0 {
		t.Fatalf("resolved alert should not occupy first screen: %+v", resolved.Items)
	}
	if resolved.State != StateOutdated || !resolved.Refreshing {
		t.Fatalf("changed facts should mark snapshot outdated/refreshing: %+v", resolved)
	}
	if len(resolved.Routine.HealthyOngoings) != 2 {
		t.Fatalf("both healthy ongoings should be folded: %+v", resolved.Routine)
	}
}

func TestRenderFallbacksWhenModelUnavailable(t *testing.T) {
	alert := newCard("ongoing", "active", "磁盘巡检")
	alert.Health = "critical"
	review := newCard("todo", "review", "验收任务")
	source := newSource(alert, review)
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)

	view := Render(source, store.ProjectOverviewSnapshot{}, false, now)
	if view.State != StateNoModel || view.SummarySource != "fallback" || view.Summary != "" {
		t.Fatalf("no model must fall back to program facts: %+v", view)
	}
	if len(view.Items) != 2 || view.Items[0].CardID != alert.ID.String() || view.Items[1].CardID != review.ID.String() {
		t.Fatalf("program facts must still be listed without AI: %+v", view.Items)
	}
	if view.Items[0].AIRefined {
		t.Fatal("fallback items must not claim AI refinement")
	}
}

func TestRenderStateTransitionsFailedGeneratingOutdated(t *testing.T) {
	alert := newCard("ongoing", "active", "磁盘巡检")
	alert.Health = "critical"
	source := newSource(alert)
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	fingerprint := FingerprintSource(source)

	// 生成中：无快照，无失败记录。
	view := Render(source, store.ProjectOverviewSnapshot{}, true, now)
	if view.State != StateGenerating || !view.Refreshing || len(view.Items) != 1 {
		t.Fatalf("expected generating state with fallback items: %+v", view)
	}

	// 失败：无历史摘要 + 当前指纹失败且在退避窗口内。
	failed := store.ProjectOverviewSnapshot{Exists: true, AttemptFingerprint: fingerprint, ErrorCode: "invalid_output", AttemptedAt: now.Add(-time.Minute)}
	view = Render(source, failed, true, now)
	if view.State != StateFailed || view.Refreshing || view.ErrorCode != "invalid_output" {
		t.Fatalf("expected failed state with error code: %+v", view)
	}
	if len(view.Items) != 1 || view.SummarySource != "fallback" {
		t.Fatalf("failed state must still show program facts: %+v", view)
	}

	// 退避过后应重新触发刷新。
	view = Render(source, failed, true, now.Add(RetryBackoff+time.Minute))
	if view.State != StateGenerating || !view.Refreshing {
		t.Fatalf("after backoff should retry generation: %+v", view)
	}

	// 有过期摘要但指纹变化：保留上次摘要 + 标记过期，仍以实时事实为准。
	factKey := BuildFacts(source)[0].Key
	stored := Stored{Summary: "上次结论", Items: []StoredItem{{Key: "fact:" + factKey, FactKey: factKey, CardID: alert.ID.String(), Title: "旧标题", NextStep: "旧下一步"}}}
	oldSnapshot := snapshotFor(t, source, stored.Summary, stored, now.Add(-time.Hour))
	changed := withCards(source, alert)
	changed.Cards[0].PendingApprovals = 1
	view = Render(changed, oldSnapshot, true, now)
	if view.State != StateOutdated || !view.Refreshing || view.SummarySource != "ai" || view.Summary != "上次结论" {
		t.Fatalf("expected outdated state with previous AI summary: %+v", view)
	}
	if len(view.Items) != 2 || view.Items[0].CardID != alert.ID.String() {
		t.Fatalf("live facts should be merged into outdated view: %+v", view.Items)
	}
	if view.GeneratedAt == nil {
		t.Fatal("outdated view should still expose last generated time")
	}

	// 过期且刷新失败：停止刷新但标明失败，仍展示上次摘要。
	outdatedFailed := oldSnapshot
	outdatedFailed.AttemptFingerprint = FingerprintSource(changed)
	outdatedFailed.ErrorCode = "model_error"
	outdatedFailed.AttemptedAt = now.Add(-time.Minute)
	view = Render(changed, outdatedFailed, true, now)
	if view.State != StateOutdated || view.Refreshing || view.ErrorCode != "model_error" {
		t.Fatalf("expected outdated failed state without refreshing: %+v", view)
	}
}

func TestModelReady(t *testing.T) {
	if ModelReady(store.AgentSettings{}) {
		t.Fatal("empty settings should not be ready")
	}
	enabledOnly := store.AgentSettings{}
	enabledOnly.BuiltinAgentEnabled = true
	if ModelReady(enabledOnly) {
		t.Fatal("enabled without routes should not be ready")
	}
	disabled := store.AgentSettings{Routes: []store.ModelRoute{{Enabled: true}}}
	if ModelReady(disabled) {
		t.Fatal("disabled builtin agent should not be ready")
	}
	ready := store.AgentSettings{Routes: []store.ModelRoute{{Enabled: false}, {Enabled: true}}}
	ready.BuiltinAgentEnabled = true
	if !ModelReady(ready) {
		t.Fatal("enabled route should be ready")
	}
}

func TestParseModelOutputRejectsInvalidAndUnsafeEntries(t *testing.T) {
	alert := newCard("ongoing", "active", "磁盘巡检")
	alert.Health = "critical"
	discussion := newCard("discussion", "active", "发布讨论")
	discussion.Messages = []store.OverviewMessage{{EventID: uuid.New(), Sequence: 3, AuthorKind: "human", Content: "hi"}}
	archived := newCard("discussion", "archived", "旧讨论")
	source := newSource(alert, discussion, archived)
	facts := BuildFacts(source)

	if _, err := ParseModelOutput(`{"summary":" ","items":[],"routine_notes":[]}`, source, facts); err == nil {
		t.Fatal("empty summary must be rejected")
	}
	if _, err := ParseModelOutput(`{"summary":"ok","items":[],"routine_notes":[],"extra":1}`, source, facts); err == nil {
		t.Fatal("unknown fields must be rejected")
	}
	if _, err := ParseModelOutput(`{"summary":"ok","items":[],"routine_notes":[]} trailing`, source, facts); err == nil {
		t.Fatal("trailing content must be rejected")
	}

	raw := `{"summary":"磁盘告急。","items":[` +
		`{"fact_id":"` + facts[0].Key + `","title":"磁盘只剩 3%","next_step":"先暂停写入"},` +
		`{"fact_id":"` + facts[0].Key + `","title":"重复条目","next_step":"应丢弃"},` +
		`{"fact_id":"ongoing_alert:critical:ghost","title":"幽灵事实","next_step":"应丢弃"},` +
		`{"message_card_id":"` + discussion.ID.String() + `","title":"发布讨论等你回复","next_step":"确认时间"},` +
		`{"message_card_id":"` + archived.ID.String() + `","title":"归档卡片","next_step":"应丢弃"},` +
		`{"message_card_id":"` + uuid.NewString() + `","title":"不存在卡片","next_step":"应丢弃"},` +
		`{"title":"没有归属","next_step":"应丢弃"}` +
		`],"routine_notes":[` +
		`{"card_id":"` + discussion.ID.String() + `","note":"讨论在推进"},` +
		`{"card_id":"` + archived.ID.String() + `","note":"归档应丢弃"},` +
		`{"card_id":"` + discussion.ID.String() + `","note":"重复应丢弃"}` +
		`]}`
	stored, err := ParseModelOutput(raw, source, facts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if stored.Summary != "磁盘告急。" || len(stored.Items) != 2 {
		t.Fatalf("unexpected stored items: %+v", stored)
	}
	if stored.Items[0].FactKey != facts[0].Key || stored.Items[0].Title != "磁盘只剩 3%" {
		t.Fatalf("unexpected fact item: %+v", stored.Items[0])
	}
	if stored.Items[1].FactKey != "" || stored.Items[1].CardID != discussion.ID.String() {
		t.Fatalf("unexpected message item: %+v", stored.Items[1])
	}
	if len(stored.RoutineNotes) != 1 || stored.RoutineNotes[0].CardID != discussion.ID.String() {
		t.Fatalf("unexpected routine notes: %+v", stored.RoutineNotes)
	}

	// 没有可见消息的卡片不能被 AI 凭空生成“需回复”条目。
	noMessageChat := newCard("discussion", "active", "空讨论")
	sourceNoMessages := newSource(noMessageChat)
	stored, err = ParseModelOutput(`{"summary":"ok","items":[{"message_card_id":"`+noMessageChat.ID.String()+`","title":"t","next_step":"n"}],"routine_notes":[]}`, sourceNoMessages, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(stored.Items) != 0 {
		t.Fatalf("card without visible messages must not produce AI item: %+v", stored.Items)
	}
}

func TestBuildModelInputIncludesPreviousOpenItemsAndBoundedMessages(t *testing.T) {
	alert := newCard("ongoing", "active", "磁盘巡检")
	alert.Health = "critical"
	chat := newCard("discussion", "active", "发布讨论")
	chat.Messages = []store.OverviewMessage{
		{EventID: uuid.New(), Sequence: 2, AuthorKind: "human", Content: "最新一条"},
		{EventID: uuid.New(), Sequence: 1, AuthorKind: "cycle_agent", Content: "更早一条"},
	}
	source := newSource(alert, chat)
	facts := BuildFacts(source)
	previous := Stored{
		Summary: "上次摘要",
		Items:   []StoredItem{{FactKey: facts[0].Key, Title: "磁盘只剩 3%", NextStep: "先暂停写入"}},
	}
	input := BuildModelInput(source, facts, previous, time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC))
	if len(input.Facts) != 1 || input.Facts[0].FactID != facts[0].Key {
		t.Fatalf("facts missing in model input: %+v", input.Facts)
	}
	if input.PreviousSummary != "上次摘要" || len(input.PreviousOpenItems) != 1 || input.PreviousOpenItems[0] != "磁盘只剩 3%：先暂停写入" {
		t.Fatalf("previous context missing: %+v", input)
	}
	if len(input.ContextMessages) != 2 || input.ContextMessages[0].Text != "最新一条" {
		t.Fatalf("visible messages missing: %+v", input.ContextMessages)
	}
}
