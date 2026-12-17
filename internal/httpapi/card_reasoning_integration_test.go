package httpapi

// 会话级思考强度的端到端验证：覆盖覆盖值的持久化、连续发送沿用、
// 排队期间改档不影响已入队消息、跨卡隔离，以及「恢复默认」重新跟随路由默认。

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
)

func createTestDiscussion(t *testing.T, handler http.Handler, cookie *http.Cookie, projectName string) cardResponse {
	t.Helper()
	projectRecorder := doJSON(t, handler, http.MethodPost, "/api/v1/projects", map[string]any{
		"name": projectName, "description": "",
	}, cookie, nil)
	if projectRecorder.Code != http.StatusCreated {
		t.Fatalf("create project: %d %s", projectRecorder.Code, projectRecorder.Body.String())
	}
	var project projectResponse
	decodeRecorder(t, projectRecorder, &project)

	cardRecorder := doJSON(t, handler, http.MethodPost, "/api/v1/projects/"+project.ID+"/discussions", map[string]any{}, cookie, nil)
	if cardRecorder.Code != http.StatusCreated {
		t.Fatalf("create discussion: %d %s", cardRecorder.Code, cardRecorder.Body.String())
	}
	var card cardResponse
	decodeRecorder(t, cardRecorder, &card)
	return card
}

// enqueueComment 入队一条人类留言，返回 CycleDock 生成的 turn id。
func enqueueComment(t *testing.T, handler http.Handler, cookie *http.Cookie, cardID, key, content string) string {
	t.Helper()
	recorder := doJSON(t, handler, http.MethodPost, "/api/v1/cards/"+cardID+"/comments", map[string]any{
		"content": content, "dispatch_mode": "enqueue",
	}, cookie, map[string]string{"Idempotency-Key": key})
	if recorder.Code != http.StatusCreated {
		t.Fatalf("enqueue comment: %d %s", recorder.Code, recorder.Body.String())
	}
	var body struct {
		TurnID string `json:"turn_id"`
	}
	decodeRecorder(t, recorder, &body)
	if body.TurnID == "" {
		t.Fatalf("enqueue comment returned empty turn id")
	}
	return body.TurnID
}

func setCardEffort(t *testing.T, handler http.Handler, cookie *http.Cookie, cardID, effort string) map[string]any {
	t.Helper()
	recorder := doJSON(t, handler, http.MethodPut, "/api/v1/cards/"+cardID+"/reasoning-effort", map[string]any{
		"reasoning_effort": effort,
	}, cookie, nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("set card effort %q: %d %s", effort, recorder.Code, recorder.Body.String())
	}
	var body map[string]any
	decodeRecorder(t, recorder, &body)
	return body
}

func TestCardSessionReasoningEffortOverride(t *testing.T) {
	handler, pool, _ := newHTTPIntegration(t)
	cookie := loginOwnerCookie(t, handler)

	// 先保存一条 CPA 路由：档位由路由上的手填配置给出（内置模型档位表已退休）。
	upstream := newFakeReasoningUpstream(t, `{"data":[{"id":"deepseek-v4.1-flash"}]}`)
	saved := saveSingleRoute(t, handler, cookie, map[string]any{
		"id": uuid.NewString(), "enabled": true, "provider_type": "openai_compatible",
		"provider_base_url": upstream.baseURL(), "model": "deepseek-v4.1-flash",
		"reasoning_effort": "", "reasoning_suffix_compatible": true,
		"reasoning_levels_manual": "low, medium, high",
	})
	if saved.Code != http.StatusOK {
		t.Fatalf("save route: %d %s", saved.Code, saved.Body.String())
	}

	cardA := createTestDiscussion(t, handler, cookie, "Reasoning A")
	cardB := createTestDiscussion(t, handler, cookie, "Reasoning B")

	// 选择「高」：立刻回显。
	body := setCardEffort(t, handler, cookie, cardA.ID, "high")
	if body["preferred_reasoning_effort"] != "high" {
		t.Fatalf("echo effort = %v, want high", body["preferred_reasoning_effort"])
	}

	// 第一条消息在入队时就定格为 high。
	turnOne := enqueueComment(t, handler, cookie, cardA.ID, "session-effort-1", "first")
	var snapshotOne string
	if err := pool.QueryRow(context.Background(),
		`SELECT reasoning_effort FROM card_turns WHERE id = $1`, uuid.MustParse(turnOne)).Scan(&snapshotOne); err != nil {
		t.Fatalf("load turn snapshot: %v", err)
	}
	if snapshotOne != "high" {
		t.Fatalf("turn snapshot = %q, want high", snapshotOne)
	}

	// 排队期间改成「中」：已排队消息不受影响，新消息用新档位。
	setCardEffort(t, handler, cookie, cardA.ID, "medium")
	var reloadedSnapshot string
	if err := pool.QueryRow(context.Background(),
		`SELECT reasoning_effort FROM card_turns WHERE id = $1`, uuid.MustParse(turnOne)).Scan(&reloadedSnapshot); err != nil {
		t.Fatalf("reload turn snapshot: %v", err)
	}
	if reloadedSnapshot != "high" {
		t.Fatalf("queued turn was rewritten to %q, want high", reloadedSnapshot)
	}
	turnTwo := enqueueComment(t, handler, cookie, cardA.ID, "session-effort-2", "second")
	var snapshotTwo string
	if err := pool.QueryRow(context.Background(),
		`SELECT reasoning_effort FROM card_turns WHERE id = $1`, uuid.MustParse(turnTwo)).Scan(&snapshotTwo); err != nil {
		t.Fatalf("load second turn snapshot: %v", err)
	}
	if snapshotTwo != "medium" {
		t.Fatalf("second turn snapshot = %q, want medium", snapshotTwo)
	}

	// 重新加载卡片（刷新、切卡再回来）仍保留会话选择。
	detailRecorder := doJSON(t, handler, http.MethodGet, "/api/v1/cards/"+cardA.ID, nil, cookie, nil)
	if detailRecorder.Code != http.StatusOK {
		t.Fatalf("get card A: %d %s", detailRecorder.Code, detailRecorder.Body.String())
	}
	var detailA cardDetailResponse
	decodeRecorder(t, detailRecorder, &detailA)
	if detailA.Card.PreferredReasoningEffort != "medium" {
		t.Fatalf("reloaded card effort = %q, want medium", detailA.Card.PreferredReasoningEffort)
	}

	// 另一张卡不受影响。
	detailB := doJSON(t, handler, http.MethodGet, "/api/v1/cards/"+cardB.ID, nil, cookie, nil)
	if detailB.Code != http.StatusOK {
		t.Fatalf("get card B: %d %s", detailB.Code, detailB.Body.String())
	}
	var detailBBody cardDetailResponse
	decodeRecorder(t, detailB, &detailBBody)
	if detailBBody.Card.PreferredReasoningEffort != "" {
		t.Fatalf("card B effort = %q, want empty", detailBBody.Card.PreferredReasoningEffort)
	}

	// 恢复默认：清空覆盖，新消息不再指定任何档位。
	cleared := setCardEffort(t, handler, cookie, cardA.ID, "")
	if cleared["preferred_reasoning_effort"] != "" {
		t.Fatalf("cleared effort = %v, want empty", cleared["preferred_reasoning_effort"])
	}
	turnThree := enqueueComment(t, handler, cookie, cardA.ID, "session-effort-3", "third")
	var snapshotThree string
	if err := pool.QueryRow(context.Background(),
		`SELECT reasoning_effort FROM card_turns WHERE id = $1`, uuid.MustParse(turnThree)).Scan(&snapshotThree); err != nil {
		t.Fatalf("load third turn snapshot: %v", err)
	}
	if snapshotThree != "" {
		t.Fatalf("third turn snapshot = %q, want empty", snapshotThree)
	}

	// 全局路由配置没有被会话选择改写。
	settings := doJSON(t, handler, http.MethodGet, "/api/v1/agent/settings", nil, cookie, nil)
	if settings.Code != http.StatusOK {
		t.Fatalf("get agent settings: %d %s", settings.Code, settings.Body.String())
	}
	var settingsBody agentSettingsResponse
	decodeRecorder(t, settings, &settingsBody)
	if len(settingsBody.Routes) != 1 || settingsBody.Routes[0].ReasoningEffort != "" {
		t.Fatalf("route effort was mutated by session override: %+v", settingsBody.Routes)
	}
}

func TestCardSessionReasoningEffortRejectsUnsupported(t *testing.T) {
	handler, _, _ := newHTTPIntegration(t)
	cookie := loginOwnerCookie(t, handler)
	upstream := newFakeReasoningUpstream(t, `{"data":[{"id":"deepseek-v4.1-flash"}]}`)
	saved := saveSingleRoute(t, handler, cookie, map[string]any{
		"id": uuid.NewString(), "enabled": true, "provider_type": "openai_compatible",
		"provider_base_url": upstream.baseURL(), "model": "deepseek-v4.1-flash",
		"reasoning_suffix_compatible": true,
		"reasoning_levels_manual":     "low, medium, high",
	})
	if saved.Code != http.StatusOK {
		t.Fatalf("save route: %d %s", saved.Code, saved.Body.String())
	}
	card := createTestDiscussion(t, handler, cookie, "Reasoning Reject")

	recorder := doJSON(t, handler, http.MethodPut, "/api/v1/cards/"+card.ID+"/reasoning-effort", map[string]any{
		"reasoning_effort": "ultra",
	}, cookie, nil)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("unsupported level status=%d body=%s", recorder.Code, recorder.Body.String())
	}
}
