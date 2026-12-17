package httpapi

// 思考强度下发方式的端到端验证：同一个模型 ID gpt-6.3-astra 配三种不同的模拟上游，
// 从「能力判定 → 保存/回读 → 实际请求」整条链路确认下发方式，而不是只看某个中间函数。
//
// 这里刻意不直接给请求注入 ReasoningDelivery：下发方式由保存逻辑按证据推导并落库，
// 测试再从数据库读回落库值去发请求，走的是与 Runner 相同的请求构造代码。

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/auth"
	"github.com/uvwt/CycleDock/internal/modelclient"
	"github.com/uvwt/CycleDock/internal/sqldb"
)

// fakeReasoningUpstream 是一个可切换目录行为的假上游：
// modelsBody 为空时 /models 直接 404，模拟“上游没有能力声明”或目录不可用。
type fakeReasoningUpstream struct {
	server     *httptest.Server
	modelsBody string
	// probeStatus/probeBody 模拟 CPA 那种“非法后缀被拒绝并枚举合法档位”的 4xx，
	// 只有带括号后缀的探测请求会命中；正常请求仍返回成功。
	probeStatus int
	probeBody   string

	mu            sync.Mutex
	lastChat      map[string]any
	chatCallCount int
}

func newFakeReasoningUpstream(t *testing.T, modelsBody string) *fakeReasoningUpstream {
	t.Helper()
	upstream := &fakeReasoningUpstream{modelsBody: modelsBody}
	upstream.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/models"):
			upstream.mu.Lock()
			body := upstream.modelsBody
			upstream.mu.Unlock()
			if body == "" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, body)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/chat/completions"):
			decoded := map[string]any{}
			if err := json.NewDecoder(r.Body).Decode(&decoded); err != nil {
				t.Errorf("decode chat request: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			upstream.mu.Lock()
			upstream.lastChat = decoded
			upstream.chatCallCount++
			model, _ := decoded["model"].(string)
			probeStatus, probeBody := upstream.probeStatus, upstream.probeBody
			upstream.mu.Unlock()
			// 带括号的模型名是后缀校验探测的特征：按配置返回 4xx 与档位清单。
			if probeBody != "" && probeStatus > 0 && strings.Contains(model, "(") {
				w.WriteHeader(probeStatus)
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, probeBody)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{"message": map[string]any{"role": "assistant", "content": "ok"}}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.server.Close)
	return upstream
}

// baseURL 返回可直接写入路由的服务地址。
func (u *fakeReasoningUpstream) baseURL() string { return u.server.URL + "/v1" }

// setModelsBody 切换目录行为：传空字符串模拟 /models 404（目录不可用）。
func (u *fakeReasoningUpstream) setModelsBody(body string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.modelsBody = body
}

// setChatProbeError 让带括号后缀的探测请求返回一次明确的 4xx 档位清单错误。
func (u *fakeReasoningUpstream) setChatProbeError(status int, body string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.probeStatus = status
	u.probeBody = body
}

// chatCalls 返回上游收到的 chat/completions 次数，用来断言“没有发出多余探测”。
func (u *fakeReasoningUpstream) chatCalls() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.chatCallCount
}

func (u *fakeReasoningUpstream) lastChatRequest(t *testing.T) map[string]any {
	t.Helper()
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.lastChat == nil {
		t.Fatal("上游没有收到 chat/completions 请求")
	}
	return u.lastChat
}

// storedRouteReasoning 读回落库的路由档位字段，作为“保存后的真实状态”。
type storedRouteReasoning struct {
	model    string
	effort   string
	levels   string
	source   string
	delivery string
}

func readStoredRouteReasoning(t *testing.T, pool *sqldb.DB, routeID string) storedRouteReasoning {
	t.Helper()
	var stored storedRouteReasoning
	err := pool.QueryRow(context.Background(),
		`SELECT model, reasoning_effort, reasoning_levels, reasoning_levels_source, reasoning_delivery
		 FROM workspace_model_routes WHERE id = $1`, uuid.MustParse(routeID),
	).Scan(&stored.model, &stored.effort, &stored.levels, &stored.source, &stored.delivery)
	if err != nil {
		t.Fatalf("读取落库路由失败: %v", err)
	}
	return stored
}

// sendChatWithStoredRoute 按落库值发一次真实 Chat Completions 请求，并返回上游收到的请求体。
func sendChatWithStoredRoute(
	t *testing.T,
	upstream *fakeReasoningUpstream,
	stored storedRouteReasoning,
	effort string,
) map[string]any {
	t.Helper()
	if _, err := modelclient.New().Complete(context.Background(), modelclient.Config{
		BaseURL:           upstream.baseURL(),
		Model:             stored.model,
		Timeout:           5 * time.Second,
		ReasoningEffort:   effort,
		ReasoningDelivery: stored.delivery,
	}, []modelclient.Message{{Role: "user", Content: "hi"}}, nil); err != nil {
		t.Fatalf("发送 chat 请求失败: %v", err)
	}
	return upstream.lastChatRequest(t)
}

// TestReasoningDeliverySameModelIDDifferentUpstreams 用同一个模型 ID 覆盖四种下游行为：
// CPA 后缀、普通服务声明档位、普通服务无声明、以及旧配置重新保存。
func TestReasoningDeliverySameModelIDDifferentUpstreams(t *testing.T) {
	t.Run("CPA 上游：确认兼容后缀后只拼一次后缀", func(t *testing.T) {
		handler, pool, _ := newHTTPIntegration(t)
		cookie := loginOwnerCookie(t, handler)
		// CPA 的 /models 只给模型 ID，不给档位声明；档位由用户在路由上显式填写。
		upstream := newFakeReasoningUpstream(t, `{"data":[{"id":"gpt-6.3-astra"}]}`)
		routeID := uuid.NewString()

		saved := saveSingleRoute(t, handler, cookie, map[string]any{
			"id": routeID, "enabled": true, "provider_type": "openai_compatible",
			"provider_base_url": upstream.baseURL(), "model": "gpt-6.3-astra",
			"reasoning_effort": "high", "reasoning_suffix_compatible": true,
			"reasoning_levels_manual": "low, medium, high, xhigh, max",
		})
		if saved.Code != http.StatusOK {
			t.Fatalf("保存 CPA 路由: %d %s", saved.Code, saved.Body.String())
		}
		var savedBody agentSettingsResponse
		decodeRecorder(t, saved, &savedBody)
		route := savedBody.Routes[0]
		if !route.ReasoningSuffixCompatible {
			t.Fatalf("CPA 路由未标记后缀兼容: %+v", route)
		}
		if len(route.ReasoningLevels) != 5 || route.ReasoningLevelsSource != modelclient.ReasoningSourceManual {
			t.Fatalf("CPA 档位 = %+v source=%q", route.ReasoningLevels, route.ReasoningLevelsSource)
		}

		stored := readStoredRouteReasoning(t, pool, routeID)
		if stored.delivery != modelclient.ReasoningDeliveryModelSuffix {
			t.Fatalf("CPA 落库下发方式 = %q, want %q", stored.delivery, modelclient.ReasoningDeliveryModelSuffix)
		}
		request := sendChatWithStoredRoute(t, upstream, stored, stored.effort)
		if got := request["model"]; got != "gpt-6.3-astra(high)" {
			t.Fatalf("上游收到的模型名 = %v, want gpt-6.3-astra(high)", got)
		}
		if _, exists := request["reasoning_effort"]; exists {
			t.Fatalf("后缀方式不应同时带 reasoning_effort: %#v", request)
		}
		if strings.Count(fmt.Sprint(request["model"]), "(") != 1 {
			t.Fatalf("后缀被重复拼接: %v", request["model"])
		}
	})

	t.Run("普通上游声明档位：走标准字段且模型名不带后缀", func(t *testing.T) {
		handler, pool, _ := newHTTPIntegration(t)
		cookie := loginOwnerCookie(t, handler)
		upstream := newFakeReasoningUpstream(t,
			`{"data":[{"id":"gpt-6.3-astra","supported_reasoning_levels":["low","medium","high"]}]}`)
		routeID := uuid.NewString()

		saved := saveSingleRoute(t, handler, cookie, map[string]any{
			"id": routeID, "enabled": true, "provider_type": "openai_compatible",
			"provider_base_url": upstream.baseURL(), "model": "gpt-6.3-astra",
			"reasoning_effort": "high",
		})
		if saved.Code != http.StatusOK {
			t.Fatalf("保存普通路由: %d %s", saved.Code, saved.Body.String())
		}
		var savedBody agentSettingsResponse
		decodeRecorder(t, saved, &savedBody)
		route := savedBody.Routes[0]
		if route.ReasoningSuffixCompatible {
			t.Fatalf("普通服务不应被当成 CPA: %+v", route)
		}
		if len(route.ReasoningLevels) != 3 || route.ReasoningLevelsSource != modelclient.ReasoningSourceProvider {
			t.Fatalf("普通服务档位 = %+v source=%q", route.ReasoningLevels, route.ReasoningLevelsSource)
		}

		stored := readStoredRouteReasoning(t, pool, routeID)
		if stored.delivery != modelclient.ReasoningDeliveryChatField {
			t.Fatalf("普通服务落库下发方式 = %q, want %q", stored.delivery, modelclient.ReasoningDeliveryChatField)
		}
		request := sendChatWithStoredRoute(t, upstream, stored, stored.effort)
		if got := request["model"]; got != "gpt-6.3-astra" {
			t.Fatalf("上游收到的模型名 = %v, want gpt-6.3-astra（不得拼后缀）", got)
		}
		if got := request["reasoning_effort"]; got != "high" {
			t.Fatalf("reasoning_effort = %v, want high", got)
		}
	})

	t.Run("普通上游没有声明：不产生伪档位也不改写请求", func(t *testing.T) {
		handler, pool, _ := newHTTPIntegration(t)
		cookie := loginOwnerCookie(t, handler)
		upstream := newFakeReasoningUpstream(t, `{"data":[{"id":"gpt-6.3-astra"}]}`)
		routeID := uuid.NewString()

		// 同名模型 + 没有声明 + 没勾选 CPA 兼容：不应凭空多出五档。
		rejected := saveSingleRoute(t, handler, cookie, map[string]any{
			"id": routeID, "enabled": true, "provider_type": "openai_compatible",
			"provider_base_url": upstream.baseURL(), "model": "gpt-6.3-astra",
			"reasoning_effort": "high",
		})
		if rejected.Code != http.StatusBadRequest {
			t.Fatalf("无能力证据的档位应被拒绝: %d %s", rejected.Code, rejected.Body.String())
		}

		saved := saveSingleRoute(t, handler, cookie, map[string]any{
			"id": routeID, "enabled": true, "provider_type": "openai_compatible",
			"provider_base_url": upstream.baseURL(), "model": "gpt-6.3-astra",
			"reasoning_effort": "",
		})
		if saved.Code != http.StatusOK {
			t.Fatalf("保存无档位路由: %d %s", saved.Code, saved.Body.String())
		}
		var savedBody agentSettingsResponse
		decodeRecorder(t, saved, &savedBody)
		if levels := savedBody.Routes[0].ReasoningLevels; len(levels) != 0 {
			t.Fatalf("无声明模型不应显示档位: %+v", levels)
		}

		card := createTestDiscussion(t, handler, cookie, "Reasoning Same ID")
		setEffort := doJSON(t, handler, http.MethodPut, "/api/v1/cards/"+card.ID+"/reasoning-effort",
			map[string]any{"reasoning_effort": "high"}, cookie, nil)
		if setEffort.Code != http.StatusBadRequest {
			t.Fatalf("无档位模型应拒绝会话覆盖: %d %s", setEffort.Code, setEffort.Body.String())
		}

		stored := readStoredRouteReasoning(t, pool, routeID)
		if stored.delivery != "" {
			t.Fatalf("无能力证据的路由不应有下发方式, got %q", stored.delivery)
		}
		request := sendChatWithStoredRoute(t, upstream, stored, "")
		if got := request["model"]; got != "gpt-6.3-astra" {
			t.Fatalf("上游收到的模型名 = %v, want gpt-6.3-astra", got)
		}
		if _, exists := request["reasoning_effort"]; exists {
			t.Fatalf("无档位路由不应带 reasoning_effort: %#v", request)
		}
	})

	t.Run("旧手写后缀配置：恢复默认后仍可改档", func(t *testing.T) {
		handler, pool, _ := newHTTPIntegration(t)
		cookie := loginOwnerCookie(t, handler)
		upstream := newFakeReasoningUpstream(t, `{"data":[{"id":"gpt-6.3-astra"}]}`)
		routeID := uuid.NewString()

		saved := saveSingleRoute(t, handler, cookie, map[string]any{
			"id": routeID, "enabled": true, "provider_type": "openai_compatible",
			"provider_base_url": upstream.baseURL(), "model": "gpt-6.3-astra",
			"reasoning_effort": "",
		})
		if saved.Code != http.StatusOK {
			t.Fatalf("保存基础路由: %d %s", saved.Code, saved.Body.String())
		}
		// 还原成升级前的样子：模型名带手写后缀，档位相关列全空。
		if _, err := pool.Exec(context.Background(),
			`UPDATE workspace_model_routes SET model = $1, reasoning_effort = '', reasoning_levels = '',
			 reasoning_levels_source = '', reasoning_delivery = '' WHERE id = $2`,
			"gpt-6.3-astra(high)", uuid.MustParse(routeID)); err != nil {
			t.Fatalf("还原旧配置失败: %v", err)
		}

		// 回读：拆成基础模型 + 档位，并保留 CPA 兼容性。
		reloaded := doJSON(t, handler, http.MethodGet, "/api/v1/agent/settings", nil, cookie, nil)
		if reloaded.Code != http.StatusOK {
			t.Fatalf("读取设置: %d %s", reloaded.Code, reloaded.Body.String())
		}
		var reloadedBody agentSettingsResponse
		decodeRecorder(t, reloaded, &reloadedBody)
		legacyRoute := reloadedBody.Routes[0]
		if legacyRoute.Model != "gpt-6.3-astra" || legacyRoute.ReasoningEffort != "high" {
			t.Fatalf("旧后缀未拆分: model=%q effort=%q", legacyRoute.Model, legacyRoute.ReasoningEffort)
		}
		if !legacyRoute.ReasoningSuffixCompatible {
			t.Fatalf("旧配置未保留 CPA 兼容性: %+v", legacyRoute)
		}
		// 内置表已退休：没有手填也没有上游声明时档位必须为空（未知），不能凭空补出五档。
		if len(legacyRoute.ReasoningLevels) != 0 || legacyRoute.ReasoningLevelsSource != "" {
			t.Fatalf("旧配置凭空出现档位: %+v", legacyRoute)
		}

		// 用户改回「默认」并重新保存：清档后兼容性仍在，模型名回到基础名。
		cleared := saveSingleRoute(t, handler, cookie, map[string]any{
			"id": routeID, "enabled": true, "provider_type": "openai_compatible",
			"provider_base_url": upstream.baseURL(), "model": "gpt-6.3-astra",
			"reasoning_effort": "", "reasoning_suffix_compatible": true,
			"reasoning_levels_manual": "low, medium, high, xhigh, max",
		})
		if cleared.Code != http.StatusOK {
			t.Fatalf("清档重新保存: %d %s", cleared.Code, cleared.Body.String())
		}
		stored := readStoredRouteReasoning(t, pool, routeID)
		if stored.model != "gpt-6.3-astra" || stored.delivery != modelclient.ReasoningDeliveryModelSuffix {
			t.Fatalf("清档后落库 model=%q delivery=%q", stored.model, stored.delivery)
		}
		request := sendChatWithStoredRoute(t, upstream, stored, stored.effort)
		if got := request["model"]; got != "gpt-6.3-astra" {
			t.Fatalf("恢复默认后模型名 = %v, want gpt-6.3-astra", got)
		}

		// 再改成「高」：仍然按后缀下发，说明清档没有丢掉已确认的能力。
		again := saveSingleRoute(t, handler, cookie, map[string]any{
			"id": routeID, "enabled": true, "provider_type": "openai_compatible",
			"provider_base_url": upstream.baseURL(), "model": "gpt-6.3-astra",
			"reasoning_effort": "high", "reasoning_suffix_compatible": true,
		})
		if again.Code != http.StatusOK {
			t.Fatalf("重新改档: %d %s", again.Code, again.Body.String())
		}
		stored = readStoredRouteReasoning(t, pool, routeID)
		request = sendChatWithStoredRoute(t, upstream, stored, stored.effort)
		if got := request["model"]; got != "gpt-6.3-astra(high)" {
			t.Fatalf("改档后模型名 = %v, want gpt-6.3-astra(high)", got)
		}
	})
}

// TestReasoningLevelsSurviveColdStartResave 覆盖冷启动重新保存：
// 新的 API 实例没有任何 /models 缓存，重新保存不能把已确认的档位判成不支持。
func TestReasoningLevelsSurviveColdStartResave(t *testing.T) {
	handler, pool, dataStore := newHTTPIntegration(t)
	cookie := loginOwnerCookie(t, handler)
	upstream := newFakeReasoningUpstream(t,
		`{"data":[{"id":"gpt-6.3-astra","supported_reasoning_levels":["low","medium","high"]}]}`)
	routeID := uuid.NewString()
	routeBody := map[string]any{
		"id": routeID, "enabled": true, "provider_type": "openai_compatible",
		"provider_base_url": upstream.baseURL(), "model": "gpt-6.3-astra",
		"reasoning_effort": "high",
	}
	saved := saveSingleRoute(t, handler, cookie, routeBody)
	if saved.Code != http.StatusOK {
		t.Fatalf("首次保存: %d %s", saved.Code, saved.Body.String())
	}
	// 目录随后不可用：冷启动实例既没有缓存，也没法现场探测。
	upstream.setModelsBody("")

	// 冷启动：同一个库、全新的 API 实例（模型目录缓存为空）。
	coldAuth, err := auth.New(pool, auth.Config{AdminPassword: httpIntegrationPassword})
	if err != nil {
		t.Fatalf("创建冷启动 auth: %v", err)
	}
	coldHandler := NewRouter(pool, dataStore, coldAuth, Config{})
	coldCookie := loginOwnerCookie(t, coldHandler)
	resaved := saveSingleRoute(t, coldHandler, coldCookie, routeBody)
	if resaved.Code != http.StatusOK {
		t.Fatalf("冷启动重新保存被拒绝: %d %s", resaved.Code, resaved.Body.String())
	}
	var resavedBody agentSettingsResponse
	decodeRecorder(t, resaved, &resavedBody)
	if len(resavedBody.Routes) != 1 || resavedBody.Routes[0].ReasoningEffort != "high" {
		t.Fatalf("冷启动后档位丢失: %+v", resavedBody.Routes)
	}
	if len(resavedBody.Routes[0].ReasoningLevels) != 3 {
		t.Fatalf("冷启动后档位列表 = %+v, want 3 档", resavedBody.Routes[0].ReasoningLevels)
	}

	// 能力与下发方式必须成对保留：只留档位、丢掉下发方式，请求里就看不到已选的 high。
	stored := readStoredRouteReasoning(t, pool, routeID)
	if stored.effort != "high" || stored.delivery != modelclient.ReasoningDeliveryChatField {
		t.Fatalf("冷启动落库 effort=%q delivery=%q, want high/%q",
			stored.effort, stored.delivery, modelclient.ReasoningDeliveryChatField)
	}
	request := sendChatWithStoredRoute(t, upstream, stored, stored.effort)
	if got := request["model"]; got != "gpt-6.3-astra" {
		t.Fatalf("冷启动后请求模型名 = %v, want gpt-6.3-astra（不得拼后缀）", got)
	}
	if got := request["reasoning_effort"]; got != "high" {
		t.Fatalf("冷启动后请求 reasoning_effort = %v, want high", got)
	}

	// 反证：目录恢复可用且上游明确没有声明，属于“确认不支持”，不能再沿用旧结论。
	upstream.setModelsBody(`{"data":[{"id":"gpt-6.3-astra"}]}`)
	rejected := saveSingleRoute(t, coldHandler, coldCookie, routeBody)
	if rejected.Code != http.StatusBadRequest {
		t.Fatalf("确认不支持后仍接受了档位: %d %s", rejected.Code, rejected.Body.String())
	}
}

// enqueueCommentWithEffort 入队一条“带着当前档位”的留言，模拟“选完立刻发送”，
// 此时卡片上的会话覆盖可能还没落库。
func enqueueCommentWithEffort(
	t *testing.T,
	handler http.Handler,
	cookie *http.Cookie,
	cardID, key, content, effort string,
) string {
	t.Helper()
	recorder := doJSON(t, handler, http.MethodPost, "/api/v1/cards/"+cardID+"/comments",
		map[string]any{
			"content": content, "dispatch_mode": "enqueue", "reasoning_effort": effort,
		}, cookie, map[string]string{"Idempotency-Key": key})
	if recorder.Code != http.StatusCreated {
		t.Fatalf("enqueue comment with effort %q: %d %s", effort, recorder.Code, recorder.Body.String())
	}
	var body struct {
		TurnID string `json:"turn_id"`
	}
	decodeRecorder(t, recorder, &body)
	if body.TurnID == "" {
		t.Fatalf("enqueue comment with effort %q returned empty turn id", effort)
	}
	return body.TurnID
}

// TestReasoningSelectionCarriesIntoEnqueuedTurn 覆盖“选档即发”：
// 选择器的保存是异步的，发言本身必须带着刚选的档位，否则这一轮用的还是上一档。
func TestReasoningSelectionCarriesIntoEnqueuedTurn(t *testing.T) {
	handler, pool, _ := newHTTPIntegration(t)
	cookie := loginOwnerCookie(t, handler)
	upstream := newFakeReasoningUpstream(t,
		`{"data":[{"id":"gpt-6.3-astra","supported_reasoning_levels":["low","medium","high"]}]}`)
	routeID := uuid.NewString()
	saved := saveSingleRoute(t, handler, cookie, map[string]any{
		"id": routeID, "enabled": true, "provider_type": "openai_compatible",
		"provider_base_url": upstream.baseURL(), "model": "gpt-6.3-astra",
		"reasoning_effort": "",
	})
	if saved.Code != http.StatusOK {
		t.Fatalf("保存路由: %d %s", saved.Code, saved.Body.String())
	}
	card := createTestDiscussion(t, handler, cookie, "Reasoning Carry")

	// 卡片覆盖仍是空：发言自带 high，入队时必须按 high 定格。
	turnID := enqueueCommentWithEffort(t, handler, cookie, card.ID, "carry-high", "carry", "high")
	var snapshot string
	if err := pool.QueryRow(context.Background(),
		`SELECT reasoning_effort FROM card_turns WHERE id = $1`,
		uuid.MustParse(turnID)).Scan(&snapshot); err != nil {
		t.Fatalf("读取入队档位: %v", err)
	}
	if snapshot != "high" {
		t.Fatalf("入队档位 = %q, want high（选完立刻发送不该沿用上一档）", snapshot)
	}
	// 真实请求：按落库路由 + 这一轮定格的档位构造，档位必须真的出现在请求里。
	stored := readStoredRouteReasoning(t, pool, routeID)
	request := sendChatWithStoredRoute(t, upstream, stored, snapshot)
	if got := request["model"]; got != "gpt-6.3-astra" {
		t.Fatalf("请求模型名 = %v, want gpt-6.3-astra", got)
	}
	if got := request["reasoning_effort"]; got != "high" {
		t.Fatalf("请求 reasoning_effort = %v, want high", got)
	}

	// 恢复默认要能在同一条路径上生效：空字符串表示这次发言跟随路由默认。
	turnReset := enqueueCommentWithEffort(t, handler, cookie, card.ID, "carry-default", "reset", "")
	if err := pool.QueryRow(context.Background(),
		`SELECT reasoning_effort FROM card_turns WHERE id = $1`,
		uuid.MustParse(turnReset)).Scan(&snapshot); err != nil {
		t.Fatalf("读取恢复默认后的入队档位: %v", err)
	}
	if snapshot != "" {
		t.Fatalf("恢复默认后入队档位 = %q, want empty", snapshot)
	}

	// 携带一个当前模型不支持的档位：直接拒绝，不能悄悄降级成别的档位。
	unsupported := doJSON(t, handler, http.MethodPost, "/api/v1/cards/"+card.ID+"/comments",
		map[string]any{
			"content": "unsupported", "dispatch_mode": "enqueue", "reasoning_effort": "max",
		}, cookie, map[string]string{"Idempotency-Key": "carry-unsupported"})
	if unsupported.Code != http.StatusBadRequest {
		t.Fatalf("不支持的档位应被拒绝: %d %s", unsupported.Code, unsupported.Body.String())
	}
}

// TestProviderTestConnectionMatchesSavedDelivery 覆盖设置页“没保存先测连接”：
// 同一份草稿必须得到和保存路径相同的下发方式，否则测的时候不带档位、真跑却带上。
func TestProviderTestConnectionMatchesSavedDelivery(t *testing.T) {
	handler, _, _ := newHTTPIntegration(t)
	cookie := loginOwnerCookie(t, handler)

	t.Run("普通服务声明档位：按标准字段下发", func(t *testing.T) {
		upstream := newFakeReasoningUpstream(t,
			`{"data":[{"id":"gpt-6.3-astra","supported_reasoning_levels":["low","medium","high"]}]}`)
		tested := doJSON(t, handler, http.MethodPost, "/api/v1/agent/provider-test", map[string]any{
			"provider_type": "openai_compatible", "provider_base_url": upstream.baseURL(),
			"model": "gpt-6.3-astra", "reasoning_effort": "high",
			"reasoning_suffix_compatible": false,
		}, cookie, nil)
		if tested.Code != http.StatusOK {
			t.Fatalf("测试连接: %d %s", tested.Code, tested.Body.String())
		}
		request := upstream.lastChatRequest(t)
		if got := request["model"]; got != "gpt-6.3-astra" {
			t.Fatalf("测试请求模型名 = %v, want gpt-6.3-astra（不得拼后缀）", got)
		}
		if got := request["reasoning_effort"]; got != "high" {
			t.Fatalf("测试请求 reasoning_effort = %v, want high", got)
		}
	})

	t.Run("勾选后缀兼容：按 CPA 后缀下发", func(t *testing.T) {
		upstream := newFakeReasoningUpstream(t, `{"data":[{"id":"gpt-6.3-astra"}]}`)
		tested := doJSON(t, handler, http.MethodPost, "/api/v1/agent/provider-test", map[string]any{
			"provider_type": "openai_compatible", "provider_base_url": upstream.baseURL(),
			"model": "gpt-6.3-astra", "reasoning_effort": "high",
			"reasoning_suffix_compatible": true,
		}, cookie, nil)
		if tested.Code != http.StatusOK {
			t.Fatalf("测试连接: %d %s", tested.Code, tested.Body.String())
		}
		request := upstream.lastChatRequest(t)
		if got := request["model"]; got != "gpt-6.3-astra(high)" {
			t.Fatalf("测试请求模型名 = %v, want gpt-6.3-astra(high)", got)
		}
		if _, exists := request["reasoning_effort"]; exists {
			t.Fatalf("后缀方式不应同时带 reasoning_effort: %#v", request)
		}
	})

	t.Run("同名普通服务未勾选：不拼后缀", func(t *testing.T) {
		upstream := newFakeReasoningUpstream(t, `{"data":[{"id":"gpt-6.3-astra"}]}`)
		tested := doJSON(t, handler, http.MethodPost, "/api/v1/agent/provider-test", map[string]any{
			"provider_type": "openai_compatible", "provider_base_url": upstream.baseURL(),
			"model": "gpt-6.3-astra", "reasoning_effort": "high",
		}, cookie, nil)
		if tested.Code != http.StatusOK {
			t.Fatalf("测试连接: %d %s", tested.Code, tested.Body.String())
		}
		request := upstream.lastChatRequest(t)
		if got := request["model"]; got != "gpt-6.3-astra" {
			t.Fatalf("测试请求模型名 = %v, want gpt-6.3-astra", got)
		}
	})
}
