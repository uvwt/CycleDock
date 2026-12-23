package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/uvwt/CycleDock/internal/modelclient"
	"github.com/uvwt/CycleDock/internal/overview"
	"github.com/uvwt/CycleDock/internal/store"
)

// 合成一个与生产默认项目同规模的项目：只追求「条目数 / 上下文消息数 / 序列化字节数」
// 三个聚合量与生产失败日志一致（生产 2026-12-20 多次手动刷新：input_items 63–66、
// input_messages 8、input_bytes 34550–34750）。全部内容为合成占位文本，不含任何真实卡片内容。
//
// 字节区间在 2026-12-22 两次随跨卡判断契约上移：每条的 card_state、消息的 created_at、
// assessment_verdicts 与判断上限表先把同一份夹具从 32576–32726 涨到约 34640；运行态条目
// 再带上 waits_for_approval 标记后实测 35034（区间 34950–35250）。条目数仍锁 66——
// 上界同步抬高后条目不再被裁，覆盖全部事实这条不变式继续由这里的 trimmed=false 断言守住。
func syntheticProductionScaleSource(t *testing.T) store.ProjectOverviewSource {
	t.Helper()
	now := time.Date(2026, 12, 20, 12, 55, 0, 0, time.UTC)
	source := store.ProjectOverviewSource{
		WorkspaceID: uuid.New(),
		ProjectID:   uuid.New(),
		ProjectName: "合成同规模项目",
		Cards:       make([]store.OverviewCard, 0, 66),
	}
	pad := func(prefix string, runes int) string {
		if n := len([]rune(prefix)); n >= runes {
			return prefix
		}
		return prefix + strings.Repeat("字", runes-len([]rune(prefix)))
	}
	base := func(kind, state string, i int) store.OverviewCard {
		return store.OverviewCard{
			ID:        uuid.New(),
			Kind:      kind,
			State:     state,
			Title:     pad("合成事项标题"+strconv.Itoa(i)+"-", 13),
			UpdatedAt: now.Add(-time.Duration(i) * time.Minute),
		}
	}

	// 30 张待验收待办 → 30 条 review_waiting 事实条目。
	for i := 0; i < 30; i++ {
		source.Cards = append(source.Cards, base("todo", "review", i))
	}
	// 18 张待放行工具审批的待办 → 18 条 pending_approval 事实条目。
	for i := 0; i < 18; i++ {
		card := base("todo", "working", 100+i)
		card.PendingApprovals = 1
		source.Cards = append(source.Cards, card)
	}
	// 10 张正在执行的待办 → 10 条 running 条目（带开始时间）。
	for i := 0; i < 10; i++ {
		card := base("todo", "working", 200+i)
		card.CurrentAttemptStatus = "running"
		card.CurrentAttemptStartedAt = now.Add(-time.Duration(i+1) * 3 * time.Minute)
		source.Cards = append(source.Cards, card)
	}
	// 8 张有可见消息的讨论 → 8 条 message 条目 + 8 条上下文消息。
	for i := 0; i < 8; i++ {
		card := base("discussion", "active", 300+i)
		card.Messages = []store.OverviewMessage{{
			EventID:    uuid.New(),
			Sequence:   int64(100 - i),
			AuthorKind: "human",
			AuthorName: "合成用户",
			Content:    pad("合成消息正文"+strconv.Itoa(i)+"：", 125),
			CreatedAt:  now.Add(-time.Duration(i) * time.Minute),
		}}
		source.Cards = append(source.Cards, card)
	}
	return source
}

// 同一条真实构造路径（BuildModelInput → CapModelInput → json.Marshal）下的规模。
func syntheticProductionScaleInput(source store.ProjectOverviewSource) (overview.ModelInput, []byte, overview.InputTrimStats) {
	now := time.Date(2026, 12, 20, 12, 55, 0, 0, time.UTC)
	input := overview.BuildModelInput(source, overview.BuildFacts(source), overview.Stored{}, now)
	capped, trim := overview.CapModelInput(input, overview.MaxModelInputBytes)
	payload, _ := json.Marshal(capped)
	return capped, payload, trim
}

// 合成的同规模有效回答：items 只改写前 12 条（修复后的上限），区块按每块 ≤8 条分区引用。
func syntheticProductionScaleAnswer(input overview.ModelInput) string {
	items := make([]map[string]any, 0, 12)
	for _, item := range input.Items {
		if len(items) >= 12 {
			break
		}
		items = append(items, map[string]any{
			"item_id": item.ItemID, "title": "改写：" + item.CardTitle, "next_step": "查看事项",
		})
	}
	attention := make([]string, 0, 8)
	running := make([]string, 0, 8)
	for _, item := range input.Items {
		switch item.Kind {
		case "fact":
			if len(attention) < 8 {
				attention = append(attention, item.ItemID)
			}
		case "running":
			if len(running) < 8 {
				running = append(running, item.ItemID)
			}
		}
	}
	sections := []map[string]any{
		{"component": "attention_list", "emphasis": "primary", "title": "先处理这些", "item_ids": attention, "actions": []string{"open_card"}},
		{"component": "running_list", "emphasis": "secondary", "title": "正在执行", "item_ids": running, "actions": []string{"open_card"}},
		{"component": "stat_strip", "emphasis": "compact", "title": "实时计数"},
	}
	payload, _ := json.Marshal(map[string]any{
		"summary": "合成概要：与生产同规模的离线样本", "items": items,
		"routine_notes": []any{}, "sections": sections,
	})
	return string(payload)
}

// 实测（非估算）：合成输入走真实构造路径后的条目数、消息数与字节数必须落在
// 生产 2026-12-20 六次手动刷新的观测区间内，且没有被体积上界裁剪（生产几次都在上界以内）。
func TestSyntheticProductionScaleInputShape(t *testing.T) {
	source := syntheticProductionScaleSource(t)
	input, payload, trim := syntheticProductionScaleInput(source)
	t.Logf("synthetic scale: cards=%d items=%d messages=%d checkins=%d routine=%d bytes=%d trimmed=%v",
		len(source.Cards), len(input.Items), len(input.ContextMessages), len(input.Checkins), len(input.Routine), len(payload), trim.Applied)
	if trim.Applied {
		t.Fatalf("synthetic production-scale input must stay under the cap without trimming: %+v", trim)
	}
	if len(input.Items) < 64 || len(input.Items) > 66 {
		t.Fatalf("synthetic items=%d, want 64–66 to match production logs", len(input.Items))
	}
	if len(input.ContextMessages) != 8 {
		t.Fatalf("synthetic context messages=%d, want 8 to match production logs", len(input.ContextMessages))
	}
	if len(payload) < 34950 || len(payload) > 35250 {
		t.Fatalf("synthetic payload=%d bytes, want within fixture 34950–35250 (production-scale with judgement contract)", len(payload))
	}
	// 组件目录与限制表必须完整：它们是校验语义，任何规模下都不能缺。
	if len(input.Limits) == 0 || len(input.Components) == 0 {
		t.Fatalf("components/limits missing from synthetic input: components=%d limits=%d", len(input.Components), len(input.Limits))
	}
}

// 同规模合成输入走真实的模型请求构造（modelclient.Complete：system + user JSON + JSON Schema）
// 与真实输出校验（ParseModelOutputFlexible）：不调用任何真实模型，只用本地假服务器。
func TestSyntheticProductionScaleRequestAndValidation(t *testing.T) {
	source := syntheticProductionScaleSource(t)
	input, payload, _ := syntheticProductionScaleInput(source)
	facts := overview.BuildFacts(source)
	schema := overview.OverviewOutputSchema()
	strict := strictSchemaCompatible(schema)

	var (
		mu           sync.Mutex
		requestBody  []byte
		requestTools bool
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		requestBody = body
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		answer := syntheticProductionScaleAnswer(input)
		resp, _ := json.Marshal(map[string]any{
			"choices": []map[string]any{{
				"message":       map[string]any{"role": "assistant", "content": answer},
				"finish_reason": "stop",
			}},
		})
		_, _ = w.Write(resp)
	}))
	defer server.Close()

	client := modelclient.New()
	completion, err := client.Complete(context.Background(), modelclient.Config{
		BaseURL:      server.URL,
		Model:        "synthetic-scale-model",
		Timeout:      10 * time.Second,
		OutputSchema: &modelclient.OutputSchema{Name: "response", Schema: schema, Strict: strict},
	}, []modelclient.Message{
		{Role: "system", Content: overview.OverviewSystemPrompt},
		{Role: "user", Content: string(payload)},
	}, nil)
	if err != nil {
		t.Fatalf("request construction against fake server failed: %v", err)
	}

	mu.Lock()
	sent := append([]byte(nil), requestBody...)
	mu.Unlock()
	var body struct {
		Model          string                `json:"model"`
		Messages       []modelclient.Message `json:"messages"`
		Tools          []json.RawMessage     `json:"tools"`
		Stream         bool                  `json:"stream"`
		ResponseFormat struct {
			Type       string                    `json:"type"`
			JSONSchema *modelclient.OutputSchema `json:"json_schema"`
		} `json:"response_format"`
	}
	if err := json.Unmarshal(sent, &body); err != nil {
		t.Fatalf("decode sent request: %v", err)
	}
	requestTools = len(body.Tools) > 0
	if requestTools {
		t.Fatalf("overview request must not expose tools, got %d", len(body.Tools))
	}
	if body.Stream {
		t.Fatalf("overview generation is a single non-streaming call")
	}
	if len(body.Messages) != 2 || body.Messages[0].Role != "system" || body.Messages[0].Content != overview.OverviewSystemPrompt {
		t.Fatalf("request must carry the overview system prompt as first system message")
	}
	if body.Messages[1].Role != "user" || len(body.Messages[1].Content) != len(payload) {
		t.Fatalf("user payload bytes=%d, want %d (production-scale synthetic input)", len(body.Messages[1].Content), len(payload))
	}
	if body.ResponseFormat.Type != "json_schema" || body.ResponseFormat.JSONSchema == nil || body.ResponseFormat.JSONSchema.Schema == nil {
		t.Fatalf("request must carry response_format json_schema")
	}
	if body.ResponseFormat.JSONSchema.Strict != strict {
		t.Fatalf("response_format strict=%v, want adapter-derived %v", body.ResponseFormat.JSONSchema.Strict, strict)
	}
	// 最大数组上限已经进入 schema（前面 1a48bb2 的修复）：模型看到的 items/sections 是有界的。
	props, _ := body.ResponseFormat.JSONSchema.Schema["properties"].(map[string]any)
	itemsProp, _ := props["items"].(map[string]any)
	if maxItems, _ := itemsProp["maxItems"].(float64); maxItems != float64(12) {
		t.Fatalf("schema items.maxItems=%v, want 12 from the real request", itemsProp["maxItems"])
	}
	t.Logf("sent request bytes=%d (model=%s, stream=%v, strict=%v, user_payload=%d)",
		len(sent), body.Model, body.Stream, body.ResponseFormat.JSONSchema.Strict, len(body.Messages[1].Content))

	// 输出侧：同一份合成回答必须走真实严格校验通过，且 12 条改写/3 个区块都有效。
	stored, recovery, err := overview.ParseModelOutputFlexible(completion.Content, source, facts)
	if err != nil {
		t.Fatalf("synthetic production-scale answer rejected: %v (kind=%s)", err, overview.ParseFailureKindOf(err))
	}
	if recovery.Recovered() {
		t.Fatalf("valid synthetic answer must not need recovery: %+v", recovery)
	}
	if len(stored.Items) != 12 || len(stored.Sections) != 3 || stored.Summary == "" {
		t.Fatalf("unexpected stored shape: items=%d sections=%d summary_len=%d", len(stored.Items), len(stored.Sections), len(stored.Summary))
	}
}

// timingTransport 记录一次模型请求的分段时点（只记时间与字节数，不记内容）：
// 请求开始（含建连投入）→ 建连完成（GotConn）→ 响应头到达 → 响应体首字节 → 读完/失败。
type timingTransport struct {
	base http.RoundTripper

	mu        sync.Mutex
	start     time.Time
	gotConn   time.Time
	headers   time.Time
	firstByte time.Time
	done      time.Time
	bytesRead int64
}

type timingBody struct {
	rc io.ReadCloser
	tt *timingTransport
}

func (b *timingBody) Read(p []byte) (int, error) {
	n, err := b.rc.Read(p)
	if n > 0 {
		b.tt.mu.Lock()
		if b.tt.firstByte.IsZero() {
			b.tt.firstByte = time.Now()
		}
		b.tt.bytesRead += int64(n)
		b.tt.mu.Unlock()
	}
	return n, err
}

func (b *timingBody) Close() error { return b.rc.Close() }

func (t *timingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.base == nil {
		t.base = http.DefaultTransport
	}
	t.mu.Lock()
	t.start = time.Now()
	t.mu.Unlock()
	trace := &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) {
			t.mu.Lock()
			if t.gotConn.IsZero() {
				t.gotConn = time.Now()
			}
			t.mu.Unlock()
		},
	}
	resp, err := t.base.RoundTrip(req.Clone(httptrace.WithClientTrace(req.Context(), trace)))
	if err != nil {
		return resp, err
	}
	t.mu.Lock()
	t.headers = time.Now()
	t.mu.Unlock()
	resp.Body = &timingBody{rc: resp.Body, tt: t}
	return resp, nil
}

type timingSnapshot struct {
	Start, GotConn, Headers, FirstByte, Done time.Time
	BytesRead                                int64
}

func (t *timingTransport) snapshot() timingSnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	return timingSnapshot{Start: t.start, GotConn: t.gotConn, Headers: t.headers, FirstByte: t.firstByte, Done: t.done, BytesRead: t.bytesRead}
}

func msFrom(start, at time.Time) string {
	if at.IsZero() || start.IsZero() {
		return "n/a"
	}
	return strconv.FormatInt(at.Sub(start).Milliseconds(), 10) + "ms"
}

// 缩时验证（不是实测模型）：单路由上限与总预算注入成 2s → 单路由 1s（按比例压缩），
// 用本地慢服务器复现「首字节之前就慢」与「首字节早到、完整返回跨过阈值」两种形态，
// 确认应用在阈值处切断并归类为超时，而不是把首字节当成模型已完成生成。
func TestCompressedSlowResponseCrossesRouteBudgetThreshold(t *testing.T) {
	// 默认值必须覆盖 2026-12-20 实测的首选路由首字节耗时（90.05s），否则线上会被必然切断。
	if got := (&Dispatcher{}).overviewRouteBudget(); got <= 90*time.Second || got != overviewRouteTimeout {
		t.Fatalf("default per-route budget=%v, must exceed the measured 90s first-byte latency and equal overviewRouteTimeout=%v", got, overviewRouteTimeout)
	}
	if got := (&Dispatcher{}).overviewGenerationBudget(); got != overviewGenerationTimeout || got < 2*overviewRouteTimeout {
		t.Fatalf("default generation budget=%v, must stay at least 2×route=%v", got, 2*overviewRouteTimeout)
	}
	compressed := &Dispatcher{overviewTimeout: 2 * time.Second}
	routeBudget := compressed.overviewRouteBudget()
	if routeBudget != time.Second {
		t.Fatalf("compressed per-route budget=%v, want 1s (2s budget injection)", routeBudget)
	}

	source := syntheticProductionScaleSource(t)
	_, payload, _ := syntheticProductionScaleInput(source)
	schema := overview.OverviewOutputSchema()

	cases := []struct {
		name        string
		handle      func(w http.ResponseWriter, r *http.Request, release <-chan struct{})
		wantFirst   bool // 是否在本路由阈值前收到过响应体首字节
		wantHeaders bool
	}{
		{
			name: "slow_before_headers_gets_cut_without_any_body_byte",
			handle: func(w http.ResponseWriter, r *http.Request, release <-chan struct{}) {
				// 生产那几次在 45s 上限内 0 输出：响应头都没到就超时。
				<-release
			},
		},
		{
			name: "early_first_byte_but_unfinished_body_still_times_out",
			handle: func(w http.ResponseWriter, r *http.Request, release <-chan struct{}) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				flusher, _ := w.(http.Flusher)
				_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"summary\":\"合成`))
				if flusher != nil {
					flusher.Flush()
				}
				<-release
			},
			wantFirst:   true,
			wantHeaders: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			release := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				tc.handle(w, r, release)
			}))
			// 先放行 handler 再关服务器；否则 httptest.Close 会等一个永远不返回的 handler。
			defer func() {
				close(release)
				server.Close()
			}()

			transport := &timingTransport{}
			client := modelclient.NewWithHTTPClient(&http.Client{Transport: transport})
			started := time.Now()
			_, err := client.Complete(context.Background(), modelclient.Config{
				BaseURL:      server.URL,
				Model:        "slow-synthetic-model",
				Timeout:      routeBudget,
				OutputSchema: &modelclient.OutputSchema{Name: "response", Schema: schema, Strict: strictSchemaCompatible(schema)},
			}, []modelclient.Message{
				{Role: "system", Content: overview.OverviewSystemPrompt},
				{Role: "user", Content: string(payload)},
			}, nil)
			elapsed := time.Since(started)
			snap := transport.snapshot()
			t.Logf("scaled route budget=%v (compressed 2s total budget); elapsed=%v headers=%s first_byte=%s bytes_read=%d",
				routeBudget, elapsed, msFrom(snap.Start, snap.Headers), msFrom(snap.Start, snap.FirstByte), snap.BytesRead)

			if err == nil {
				t.Fatalf("slow upstream crossing the route budget must time out, got success")
			}
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("expected deadline_exceeded, got %v", err)
			}
			if elapsed < 900*time.Millisecond || elapsed > 1800*time.Millisecond {
				t.Fatalf("cut elapsed=%v, want near the compressed route budget %v", elapsed, routeBudget)
			}
			if tc.wantHeaders && snap.Headers.IsZero() {
				t.Fatalf("expected response headers before the cut")
			}
			if !tc.wantHeaders && !snap.Headers.IsZero() {
				t.Fatalf("expected no response headers at all in this case")
			}
			if tc.wantFirst {
				if snap.FirstByte.IsZero() || snap.FirstByte.Sub(snap.Start) > 500*time.Millisecond {
					t.Fatalf("expected an early first body byte, got %s", msFrom(snap.Start, snap.FirstByte))
				}
				if snap.BytesRead <= 0 {
					t.Fatalf("expected partial body bytes before the cut")
				}
				// 关键点：首字节早到不等于完成，结果仍必须是超时失败，且响应未完成。
				t.Logf("first body byte arrived at %s but the call was cut at %v — first byte is NOT completion",
					msFrom(snap.Start, snap.FirstByte), elapsed)
			} else if !snap.FirstByte.IsZero() || snap.BytesRead != 0 {
				t.Fatalf("expected zero body bytes before the cut, got %d", snap.BytesRead)
			}
		})
	}
}

// TestLiveOverviewModelTimingProbe 是等主聊天回传安全凭据引用后才运行的本地直测计时方案（默认跳过）。
// 只从受信环境读入（OVERVIEW_LIVE_PROBE=1、OVERVIEW_LIVE_BASE_URL、OVERVIEW_LIVE_MODEL、
// OVERVIEW_LIVE_API_KEY），绝不打印密钥或模型正文；只输出分段时点、字节数与类别枚举。
// 它是一条路由（放宽到 OVERVIEW_LIVE_TIMEOUT_SECONDS）、直接拿 key、用 modelclient.Complete
// 复刻概要请求的 system prompt + user JSON + JSON Schema；与生产三点差异：不走工作区
// modelauth 凭据、不做三路由 failover、跑的是同规模合成数据而不是默认项目真实数据。
func TestLiveOverviewModelTimingProbe(t *testing.T) {
	if os.Getenv("OVERVIEW_LIVE_PROBE") != "1" {
		t.Skip("opt-in real-model timing probe: set OVERVIEW_LIVE_PROBE=1 and provide OVERVIEW_LIVE_BASE_URL / OVERVIEW_LIVE_MODEL / OVERVIEW_LIVE_API_KEY in a trusted local env")
	}
	baseURL := strings.TrimSpace(os.Getenv("OVERVIEW_LIVE_BASE_URL"))
	modelName := strings.TrimSpace(os.Getenv("OVERVIEW_LIVE_MODEL"))
	apiKey := os.Getenv("OVERVIEW_LIVE_API_KEY")
	if baseURL == "" || modelName == "" || apiKey == "" {
		t.Fatalf("live probe needs OVERVIEW_LIVE_BASE_URL, OVERVIEW_LIVE_MODEL, OVERVIEW_LIVE_API_KEY (names only; values are never logged)")
	}
	timeout := 150 * time.Second
	if raw := strings.TrimSpace(os.Getenv("OVERVIEW_LIVE_TIMEOUT_SECONDS")); raw != "" {
		seconds, err := strconv.Atoi(raw)
		if err != nil || seconds <= 0 {
			t.Fatalf("OVERVIEW_LIVE_TIMEOUT_SECONDS must be a positive integer")
		}
		timeout = time.Duration(seconds) * time.Second
	}

	source := syntheticProductionScaleSource(t)
	input, payload, _ := syntheticProductionScaleInput(source)
	facts := overview.BuildFacts(source)

	transport := &timingTransport{}
	client := modelclient.NewWithHTTPClient(&http.Client{Transport: transport})
	schema := overview.OverviewOutputSchema()

	var out struct {
		completion modelclient.Completion
		err        error
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		out.completion, out.err = client.Complete(context.Background(), modelclient.Config{
			BaseURL:           baseURL,
			Model:             modelName,
			APIKey:            apiKey,
			Timeout:           timeout,
			ReasoningEffort:   strings.TrimSpace(os.Getenv("OVERVIEW_LIVE_REASONING_EFFORT")),
			ReasoningDelivery: strings.TrimSpace(os.Getenv("OVERVIEW_LIVE_REASONING_DELIVERY")),
			OutputSchema:      &modelclient.OutputSchema{Name: "response", Schema: schema, Strict: strictSchemaCompatible(schema)},
		}, []modelclient.Message{
			{Role: "system", Content: overview.OverviewSystemPrompt},
			{Role: "user", Content: string(payload)},
		}, nil)
	}()

	started := time.Now()
	// 45 秒点上的状态：只记录「已完成 / 仍在等待」，不能从首字节推断模型开始生成。
	at45s := "finished_before_45s_mark"
	mark := time.NewTimer(45 * time.Second)
	defer mark.Stop()
	select {
	case <-done:
	case <-mark.C:
		select {
		case <-done:
			at45s = "finished_around_45s_mark"
		default:
			at45s = "still_in_flight_at_45s"
		}
		<-done
	}
	finishedAt := time.Since(started)

	snap := transport.snapshot()
	t.Logf("live probe (real model, single route): model=%s payload_bytes=%d items=%d messages=%d timeout=%v",
		modelName, len(payload), len(input.Items), len(input.ContextMessages), timeout)
	t.Logf("timings: connect_done=%s headers=%s first_body_byte=%s finished=%v; at45s=%s",
		msFrom(snap.Start, snap.GotConn), msFrom(snap.Start, snap.Headers), msFrom(snap.Start, snap.FirstByte), finishedAt, at45s)

	if out.err != nil {
		category := "other_error"
		switch {
		case errors.Is(out.err, context.DeadlineExceeded):
			category = "timeout"
		case errors.Is(out.err, context.Canceled):
			category = "cancelled"
		}
		var apiErr *modelclient.APIError
		if errors.As(out.err, &apiErr) {
			category = "http_status_" + strconv.Itoa(apiErr.StatusCode)
		}
		t.Logf("request failed: category=%s bytes_before_cut=%d", category, snap.BytesRead)
		return
	}
	t.Logf("completed: bytes_before_done=%d output_bytes=%d finish_reason=%s response_model=%s",
		snap.BytesRead, len(out.completion.Content), normalizeOverviewFinishReason(out.completion.FinishReason), out.completion.ResponseModel)

	stored, recovery, parseErr := overview.ParseModelOutputFlexible(out.completion.Content, source, facts)
	if parseErr != nil {
		t.Logf("parse result: rejected kind=%s (output_bytes=%d)", overview.ParseFailureKindOf(parseErr), len(out.completion.Content))
		return
	}
	t.Logf("parse result: accepted items=%d sections=%d recovered=%v", len(stored.Items), len(stored.Sections), recovery.Recovered())
}

// 同规模合成输入（66 条 / 8 条上下文消息 / ~32 KiB）上的布局拒绝：修复前的线上表现是
// parse_kind 只到 layout_field 一层，看不出到底哪一支。这里锁定两类最常见的拒绝
// （失效引用、组件不接受的字段）都能在同等规模输入下给出安全细分枚举，且分类不放宽。
func TestSyntheticProductionScaleLayoutRejectionDetail(t *testing.T) {
	source := syntheticProductionScaleSource(t)
	input, payload, _ := syntheticProductionScaleInput(source)
	facts := overview.BuildFacts(source)
	// 每次运行的 UUID 不同，字节数会在几十字节内浮动；这里只锁区间，不锁单次具体值。
	if len(input.Items) != 66 || len(input.ContextMessages) != 8 || len(payload) < 34950 || len(payload) > 35250 {
		t.Fatalf("scale fixture drifted: items=%d messages=%d bytes=%d", len(input.Items), len(input.ContextMessages), len(payload))
	}
	staleID := "msg:" + uuid.NewString()

	render := func(section map[string]any) string {
		body, _ := json.Marshal(map[string]any{
			"summary": "合成概要", "items": []any{}, "routine_notes": []any{}, "sections": []any{section},
		})
		return string(body)
	}
	cases := []struct {
		name       string
		section    map[string]any
		wantDetail string
	}{
		{
			name: "stale_section_reference_at_production_scale",
			section: map[string]any{
				"component": "attention_list", "emphasis": "primary", "title": "先处理这些",
				"item_ids": []string{staleID},
			},
			wantDetail: overview.ParseDetailItemReference,
		},
		{
			name: "component_rejects_body_at_production_scale",
			section: map[string]any{
				"component": "stat_strip", "emphasis": "compact", "title": "实时计数",
				"body": "模型硬塞的正文",
			},
			wantDetail: overview.ParseDetailUnexpectedBody,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := overview.ParseModelOutputFlexible(render(tc.section), source, facts)
			if err == nil {
				t.Fatalf("case %s must still be rejected", tc.name)
			}
			if kind := overview.ParseFailureKindOf(err); kind != overview.ParseFailureLayoutField {
				t.Fatalf("parse_kind=%s, want layout_field (err=%v)", kind, err)
			}
			if detail := overview.ParseFailureDetail(err); detail != tc.wantDetail {
				t.Fatalf("parse_detail=%q, want %q", detail, tc.wantDetail)
			}
			// 细分枚举来自闭集常量：既不是失效 ID，也不带模型写的正文。
			detail := overview.ParseFailureDetail(err)
			if strings.Contains(detail, staleID) || strings.Contains(detail, "模型硬塞的正文") {
				t.Fatalf("parse_detail leaked model content: %q", detail)
			}
		})
	}

	// 诊断日志参数里必须是独立的安全枚举键，而不是把原始错误整段塞进去。
	_, _, parseErr := overview.ParseModelOutputFlexible(render(map[string]any{
		"component": "stat_strip", "emphasis": "compact", "title": "实时计数", "body": "模型硬塞的正文",
	}), source, facts)
	diag := &overviewFailureDiagnostics{
		Stage:       overviewStageParse,
		Reason:      overviewReasonInvalidLayout,
		ParseKind:   overview.ParseFailureKindOf(parseErr),
		ParseDetail: overview.ParseFailureDetail(parseErr),
	}
	args := diag.logArgs()
	if argValue(args, "parse_detail") != overview.ParseDetailUnexpectedBody {
		t.Fatalf("parse_detail log arg missing: %v", args)
	}
	// 没有细分（例如 items 未知引用）时不凭空多出这个键。
	noDetail := (&overviewFailureDiagnostics{Stage: overviewStageParse, ParseKind: overview.ParseFailureItemUnknown}).logArgs()
	if containsKey(noDetail, "parse_detail") {
		t.Fatalf("non-layout failure must not carry parse_detail: %v", noDetail)
	}
}

// 缩时验证（不是实测模型）：把「成立于新上限的慢响应」按同样比例压缩——
// 单路由上限 100s 时，一次在 90s 才完成的响应属于正常；这里把总预算注入成 2s
// （单路由 1s），假服务器在 0.85×路由上限（≈ 新口径下的 85s）才完整返回。
// 结论应当是通过，而不是被切断：旧的 45s 上限会把这同一份响应切在半路（实测首字节 90.05s）。
// 同时确认响应内容仍走严格校验成功。
func TestSlowButWithinNewRouteBudgetCompletes(t *testing.T) {
	if overviewRouteTimeout <= 90*time.Second {
		t.Fatalf("route cap %v does not cover the measured 90s first-byte latency", overviewRouteTimeout)
	}
	compressed := &Dispatcher{overviewTimeout: 2 * time.Second}
	routeBudget := compressed.overviewRouteBudget()
	if routeBudget != time.Second {
		t.Fatalf("compressed route budget=%v, want 1s", routeBudget)
	}

	source := syntheticProductionScaleSource(t)
	input, payload, _ := syntheticProductionScaleInput(source)
	facts := overview.BuildFacts(source)
	schema := overview.OverviewOutputSchema()
	answer := syntheticProductionScaleAnswer(input)
	delay := 850 * time.Millisecond // ≈ 0.85×路由上限，对应新口径下的 ~85s；旧上限 45s 必然切它

	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(delay):
		case <-release:
			return
		}
		w.Header().Set("Content-Type", "application/json")
		resp, _ := json.Marshal(map[string]any{"choices": []map[string]any{{
			"message":       map[string]any{"role": "assistant", "content": answer},
			"finish_reason": "stop",
		}}})
		_, _ = w.Write(resp)
	}))
	defer func() {
		close(release)
		server.Close()
	}()

	client := modelclient.New()
	started := time.Now()
	completion, err := client.Complete(context.Background(), modelclient.Config{
		BaseURL:      server.URL,
		Model:        "slow-but-within-budget",
		Timeout:      routeBudget,
		OutputSchema: &modelclient.OutputSchema{Name: "response", Schema: schema, Strict: strictSchemaCompatible(schema)},
	}, []modelclient.Message{
		{Role: "system", Content: overview.OverviewSystemPrompt},
		{Role: "user", Content: string(payload)},
	}, nil)
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("a response arriving within the route budget must succeed, got %v after %v", err, elapsed)
	}
	t.Logf("slow response completed within budget: elapsed=%v budget=%v (compressed from %v, ~%.2fx)",
		elapsed, routeBudget, overviewRouteTimeout, delay.Seconds()/routeBudget.Seconds())

	stored, recovery, parseErr := overview.ParseModelOutputFlexible(completion.Content, source, facts)
	if parseErr != nil {
		t.Fatalf("slow-but-valid answer must still pass strict validation: %v", parseErr)
	}
	if recovery.Recovered() || len(stored.Items) != 12 || len(stored.Sections) != 3 {
		t.Fatalf("unexpected stored shape: recovered=%v items=%d sections=%d", recovery.Recovered(), len(stored.Items), len(stored.Sections))
	}
}

// 不变式：生成租约必须盖住整段生成预算。否则还在正常生成的项目会被当成「租约过期」，
// 放行第二次并发生成（手动刷新/后台扫描都可能再起一次调用），页面也会提前把忙态摘掉。
// 2026-12-20 把预算从 130s 抬到 240s 时这条必须一起核对。
func TestOverviewAttemptLeaseCoversGenerationBudget(t *testing.T) {
	if overview.AttemptLease <= overviewGenerationTimeout {
		t.Fatalf("attempt lease %v must exceed the generation budget %v", overview.AttemptLease, overviewGenerationTimeout)
	}
	if overview.AttemptLease <= 2*overviewRouteTimeout {
		t.Fatalf("attempt lease %v must cover two full route attempts at %v", overview.AttemptLease, overviewRouteTimeout)
	}
	t.Logf("lease=%v budget=%v route=%v", overview.AttemptLease, overviewGenerationTimeout, overviewRouteTimeout)
}
