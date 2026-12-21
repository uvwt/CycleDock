package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/uvwt/CycleDock/internal/overview"
	"github.com/uvwt/CycleDock/internal/store"
)

// overviewMissingItemsAnswer 复刻生产 2026-12-21 13:17:25Z 那次被拒输出的形态：
// JSON 完整可解析，但条目类区块省略了 item_ids → layout_field / items_missing。
const overviewMissingItemsAnswer = `{"summary":"合成概要：有一项待处理。","intro":"","items":[],"routine_notes":[],` +
	`"sections":[{"component":"attention_list","emphasis":"primary","width":"full","height":"normal",` +
	`"title":"待处理","hint":"","actions":[]}]}`

// overviewItemsRetryProbe 记录上游实际收到的调用次数与每次的系统提示，
// 用于证明重试确实只发生一次、且第二次带着纠正说明而不是原样重发。
type overviewItemsRetryProbe struct {
	mu      sync.Mutex
	calls   int
	systems []string
}

func (p *overviewItemsRetryProbe) record(system string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	p.systems = append(p.systems, system)
	return p.calls
}

func (p *overviewItemsRetryProbe) callCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func (p *overviewItemsRetryProbe) systemPrompts() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]string, len(p.systems))
	copy(out, p.systems)
	return out
}

// newOverviewItemsRetryServer 造一个上游：alwaysMissing 为 true 时每次都给缺 item_ids 的输出；
// 否则第一次给缺 item_ids 的输出、之后给合法结构化输出。
func newOverviewItemsRetryServer(t *testing.T, probe *overviewItemsRetryProbe, alwaysMissing bool) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body modelRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode overview model request: %v", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if len(body.Tools) > 0 {
			t.Errorf("overview generation must not expose tools, got %d", len(body.Tools))
		}
		var system, payload string
		for _, message := range body.Messages {
			switch message.Role {
			case "system":
				system = message.PlainText()
			case "user":
				payload = message.PlainText()
			}
		}
		var input overview.ModelInput
		if err := json.Unmarshal([]byte(payload), &input); err != nil {
			t.Errorf("overview model input is not structured JSON: %v", err)
			http.Error(w, "bad payload", http.StatusBadRequest)
			return
		}
		call := probe.record(system)
		w.Header().Set("Content-Type", "application/json")
		if alwaysMissing || call == 1 {
			writeModelResponse(t, w, overviewMissingItemsAnswer, nil)
			return
		}
		writeModelResponse(t, w, overviewStructuredAnswer(input), nil)
	}))
	t.Cleanup(server.Close)
	return server
}

// 生产失败的可恢复路径：模型第一次给出「JSON 完整但条目区块缺 item_ids」的输出，
// 严格校验照旧拒绝它；随后用一次带纠正说明的重试把概要救回来并正常落库。
// 这里同时钉住三件事：重试只发生一次、第二次请求带着纠正说明、成功后不留失败态。
func TestOverviewRefreshRetriesOnceWhenSectionLacksItemIDs(t *testing.T) {
	env := newOverviewRouteEnv(t)
	ctx := context.Background()

	probe := &overviewItemsRetryProbe{}
	server := newOverviewItemsRetryServer(t, probe, false)
	env.saveRoutes(t, store.ModelRouteInput{Enabled: true, ProviderType: "openai_compatible", ProviderBaseURL: server.URL, Model: "missing-items-then-valid"})

	env.dispatcher.refreshOverviews(ctx)

	snapshot, err := env.store.GetProjectOverviewSnapshot(ctx, env.workspaceID, env.projectID)
	if err != nil {
		t.Fatalf("load snapshot: %v", err)
	}
	if snapshot.ErrorCode != "" || snapshot.FailureCount != 0 {
		t.Fatalf("首次 items_missing 被有界重试救回后必须落成功快照，got %+v\n%s", snapshot, env.logs.String())
	}
	if snapshot.Summary == "" || snapshot.ItemsJSON == "" {
		t.Fatalf("救回的概要必须真的落库，got %+v", snapshot)
	}
	if calls := probe.callCount(); calls != 2 {
		t.Fatalf("必须恰好重试一次（共 2 次调用），got %d", calls)
	}
	systems := probe.systemPrompts()
	if len(systems) != 2 {
		t.Fatalf("期望两次系统提示，got %d", len(systems))
	}
	if strings.Contains(systems[0], overview.OverviewRetryInstruction) {
		t.Fatalf("首次请求不应带纠正说明：%q", systems[0])
	}
	if !strings.Contains(systems[1], overview.OverviewRetryInstruction) {
		t.Fatalf("重试请求必须带纠正说明：%q", systems[1])
	}
	line := findLastLogLine(env.logs, "Overview generation transport observed")
	if !strings.Contains(line, "parse_retry=items_missing,retry_recovered") {
		t.Fatalf("成功路径必须留下重试证据，日志行：%q\n%s", line, env.logs.String())
	}
	if strings.Contains(env.logs.String(), overviewMissingItemsAnswer) {
		t.Fatalf("日志不得出现模型原始输出")
	}
}

// 有界性：重试后仍然不合规时，只再调一次模型（不允许无限重试），
// 按严格校验拒绝落 invalid_output，并把重试结局写进诊断日志。
func TestOverviewRefreshBoundsItemsRetry(t *testing.T) {
	env := newOverviewRouteEnv(t)
	ctx := context.Background()

	probe := &overviewItemsRetryProbe{}
	server := newOverviewItemsRetryServer(t, probe, true)
	env.saveRoutes(t, store.ModelRouteInput{Enabled: true, ProviderType: "openai_compatible", ProviderBaseURL: server.URL, Model: "always-missing-items"})

	env.dispatcher.refreshOverviews(ctx)

	snapshot, err := env.store.GetProjectOverviewSnapshot(ctx, env.workspaceID, env.projectID)
	if err != nil {
		t.Fatalf("load snapshot: %v", err)
	}
	if snapshot.ErrorCode != overviewErrorInvalid {
		t.Fatalf("重试后仍不合规必须落 invalid_output，got %+v", snapshot)
	}
	if calls := probe.callCount(); calls != 2 {
		t.Fatalf("重试必须只发生一次，got %d 次调用", calls)
	}
	var line string
	deadline := time.Now().Add(5 * time.Second)
	for line == "" && time.Now().Before(deadline) {
		line = findLastLogLine(env.logs, "Refresh project overview failed")
		if line == "" {
			time.Sleep(20 * time.Millisecond)
		}
	}
	if line == "" {
		t.Fatalf("未等到失败日志：\n%s", env.logs.String())
	}
	for _, want := range []string{
		"error_code=invalid_output",
		"stage=parse",
		"parse_detail=items_missing",
		"parse_retry=items_missing,retry_rejected",
	} {
		if !strings.Contains(line, want) {
			t.Fatalf("失败日志缺少 %q：%s", want, line)
		}
	}
	if strings.Contains(line, overviewMissingItemsAnswer) {
		t.Fatalf("失败日志不得包含模型原始输出：%s", line)
	}
}
