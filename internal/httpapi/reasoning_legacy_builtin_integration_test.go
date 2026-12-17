package httpapi

// 存量路由里的旧内置档位表快照（reasoning_levels_source=builtin）在升级后必须立即停用。
//
// 旧版按模型名硬编码的档位会以 builtin 来源落库；内置表退休后这些行仍留在数据库里，
// 所以设置页回显与聊天选择器/发送校验这两条读取路径都要在读取时统一过滤：
// 不需要用户重新保存路由，界面就不再展示旧表推断出的档位，带旧档位发言也不再放行；
// 同时用户手填的档位、上游真实声明、仍有效的后缀探测，以及当时选定的路由默认档位
// 都要原样保留，读取本身不改写也不清空已有配置，更不会因为读页面而发出探测。

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/modelclient"
	"github.com/uvwt/CycleDock/internal/sqldb"
)

// writeLegacyBuiltinSnapshot 把一条已经保存的路由改写成旧版内置表落库时的形状：
// 旧版本按模型名硬编码的档位写进了 reasoning_levels，来源标成 builtin，
// 下发方式与路由默认档位是当时保存下来的结论。
func writeLegacyBuiltinSnapshot(t *testing.T, pool *sqldb.DB, routeID, levels, delivery, effort string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(),
		`UPDATE workspace_model_routes
		 SET reasoning_levels = $1, reasoning_levels_source = $2,
		     reasoning_delivery = $3, reasoning_effort = $4
		 WHERE id = $5`,
		levels, "builtin", delivery, effort, uuid.MustParse(routeID)); err != nil {
		t.Fatalf("改写存量路由为旧内置表快照失败: %v", err)
	}
}

// readStoredLevelsSnapshot 读回落库的自动档位快照，用来确认读取路径不会改写用户配置。
func readStoredLevelsSnapshot(t *testing.T, pool *sqldb.DB, routeID string) (string, string) {
	t.Helper()
	var levels, source string
	if err := pool.QueryRow(context.Background(),
		`SELECT reasoning_levels, reasoning_levels_source FROM workspace_model_routes WHERE id = $1`,
		uuid.MustParse(routeID)).Scan(&levels, &source); err != nil {
		t.Fatalf("读取落库档位快照失败: %v", err)
	}
	return levels, source
}

// cardDetailReasoningLevels 读取卡片详情里给聊天选择器用的档位列表。
func cardDetailReasoningLevels(t *testing.T, handler http.Handler, cookie *http.Cookie, cardID string) []string {
	t.Helper()
	recorder := doJSON(t, handler, http.MethodGet, "/api/v1/cards/"+cardID, nil, cookie, nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("读取卡片详情: %d %s", recorder.Code, recorder.Body.String())
	}
	var detail cardDetailResponse
	decodeRecorder(t, recorder, &detail)
	return detail.Card.ReasoningLevels
}

// reloadedRouteEcho 重新读取设置页回显的那条路由，不经过任何保存。
func reloadedRouteEcho(t *testing.T, handler http.Handler, cookie *http.Cookie) modelRouteResponse {
	t.Helper()
	recorder := doJSON(t, handler, http.MethodGet, "/api/v1/agent/settings", nil, cookie, nil)
	if recorder.Code != http.StatusOK {
		t.Fatalf("重新读取设置: %d %s", recorder.Code, recorder.Body.String())
	}
	var body agentSettingsResponse
	decodeRecorder(t, recorder, &body)
	if len(body.Routes) != 1 {
		t.Fatalf("routes=%+v", body.Routes)
	}
	return body.Routes[0]
}

// setupLegacyBuiltinRoute 保存一条 CPA 风格路由，再把它改写成旧内置表落库时的形状。
//
// 保存本身会为识别底层模型发一次请求（与档位无关），所以从保存后开始记基线请求数：
// 之后每多一次上游请求都说明读取或校验路径偷偷探测了档位。
func setupLegacyBuiltinRoute(t *testing.T) (
	handler http.Handler,
	pool *sqldb.DB,
	cookie *http.Cookie,
	upstream *fakeReasoningUpstream,
	routeID string,
	baselineChatCalls int,
) {
	t.Helper()
	handler, pool, _ = newHTTPIntegration(t)
	cookie = loginOwnerCookie(t, handler)
	// 模拟 CPA 风格上游：/models 只给模型 ID、不声明档位。页面读取与发送校验都不应触发后缀探测。
	upstream = newFakeReasoningUpstream(t, `{"data":[{"id":"gpt-6.3-astra"}]}`)
	routeID = uuid.NewString()
	saved := saveSingleRoute(t, handler, cookie, map[string]any{
		"id": routeID, "enabled": true, "provider_type": "openai_compatible",
		"provider_base_url": upstream.baseURL(), "model": "gpt-6.3-astra",
		"reasoning_effort": "",
	})
	if saved.Code != http.StatusOK {
		t.Fatalf("保存路由: %d %s", saved.Code, saved.Body.String())
	}
	baselineChatCalls = upstream.chatCalls()
	// 升级前的存量行：旧内置表给 gpt-6.3-astra 落了 builtin 快照，路由确认过 CPA 后缀，
	// 用户当时也选好了路由默认档位 high。
	writeLegacyBuiltinSnapshot(t, pool, routeID,
		"low,medium,high,xhigh,max", modelclient.ReasoningDeliveryModelSuffix, "high")
	return handler, pool, cookie, upstream, routeID, baselineChatCalls
}

// TestLegacyBuiltinSnapshotRetiresWithoutResave 证明升级后不需要重新保存路由，设置页就不再回显旧表档位。
func TestLegacyBuiltinSnapshotRetiresWithoutResave(t *testing.T) {
	handler, pool, cookie, upstream, routeID, baselineChatCalls := setupLegacyBuiltinRoute(t)

	// 1. 设置页回显（不重新保存）：旧内置表推断出的档位不再展示。
	route := reloadedRouteEcho(t, handler, cookie)
	if len(route.ReasoningLevels) != 0 || route.ReasoningLevelsSource != "" {
		t.Fatalf("设置页仍在回显旧内置表档位: levels=%v source=%q",
			route.ReasoningLevels, route.ReasoningLevelsSource)
	}
	if route.ReasoningEffort != "high" {
		t.Fatalf("用户选定的路由默认档位被清掉: effort=%q", route.ReasoningEffort)
	}
	// 读取不应改写数据库里的存量行。
	if levels, source := readStoredLevelsSnapshot(t, pool, routeID); levels != "low,medium,high,xhigh,max" || source != "builtin" {
		t.Fatalf("读取路径改写了存量快照: levels=%q source=%q", levels, source)
	}
	if calls := upstream.chatCalls(); calls != baselineChatCalls {
		t.Fatalf("读取设置额外触发了 %d 次上游请求，want 0", calls-baselineChatCalls)
	}
}

// TestLegacyBuiltinSnapshotNotAuthorizedForSend 证明同一条存量路由在聊天里既不展示旧表档位，
// 也不能拿旧表推断的档位选档或发言：发送校验不因旧表放行。
func TestLegacyBuiltinSnapshotNotAuthorizedForSend(t *testing.T) {
	handler, _, cookie, upstream, _, baselineChatCalls := setupLegacyBuiltinRoute(t)

	// 2. 聊天：卡片详情不给旧表档位，选择器与发送校验也不能因旧表放行。
	card := createTestDiscussion(t, handler, cookie, "Legacy Builtin")
	if levels := cardDetailReasoningLevels(t, handler, cookie, card.ID); len(levels) != 0 {
		t.Fatalf("聊天卡片仍在展示旧内置表档位: %v", levels)
	}
	effortRecorder := doJSON(t, handler, http.MethodPut, "/api/v1/cards/"+card.ID+"/reasoning-effort",
		map[string]any{"reasoning_effort": "high"}, cookie, nil)
	if effortRecorder.Code != http.StatusBadRequest {
		t.Fatalf("旧表推断的档位仍可保存为会话覆盖: %d %s", effortRecorder.Code, effortRecorder.Body.String())
	}
	// 带着旧表里的档位发言：入队前校验必须拒绝，而不是靠旧表放行。
	comment := doJSON(t, handler, http.MethodPost, "/api/v1/cards/"+card.ID+"/comments",
		map[string]any{"content": "hello", "dispatch_mode": "enqueue", "reasoning_effort": "high"},
		cookie, map[string]string{"Idempotency-Key": "legacy-builtin-send"})
	if comment.Code != http.StatusBadRequest {
		t.Fatalf("携带旧表档位发言未被拒绝: %d %s", comment.Code, comment.Body.String())
	}
	if !strings.Contains(comment.Body.String(), "unsupported_reasoning_effort") {
		t.Fatalf("unexpected send error body: %s", comment.Body.String())
	}
	if calls := upstream.chatCalls(); calls != baselineChatCalls {
		t.Fatalf("聊天读取/校验额外触发了 %d 次上游请求，want 0", calls-baselineChatCalls)
	}
}

// TestLegacyBuiltinSnapshotKeepsValidSources 同一批读取路径不能误伤仍有效的证据：
// 用户手填、上游真实声明、后缀探测都要继续回显并用于聊天选择与发送校验。
func TestLegacyBuiltinSnapshotKeepsValidSources(t *testing.T) {
	t.Run("manual", func(t *testing.T) {
		handler, _, _ := newHTTPIntegration(t)
		cookie := loginOwnerCookie(t, handler)
		upstream := newFakeReasoningUpstream(t, `{"data":[{"id":"deepseek-v4.1-flash"}]}`)
		if saved := saveSingleRoute(t, handler, cookie, map[string]any{
			"id": uuid.NewString(), "enabled": true, "provider_type": "openai_compatible",
			"provider_base_url": upstream.baseURL(), "model": "deepseek-v4.1-flash",
			"reasoning_suffix_compatible": true,
			"reasoning_levels_manual":     "low, high",
		}); saved.Code != http.StatusOK {
			t.Fatalf("保存手填路由: %d %s", saved.Code, saved.Body.String())
		}
		route := reloadedRouteEcho(t, handler, cookie)
		if route.ReasoningLevelsSource != modelclient.ReasoningSourceManual ||
			strings.Join(route.ReasoningLevels, ",") != "low,high" {
			t.Fatalf("手填档位未被保留: levels=%v source=%q",
				route.ReasoningLevels, route.ReasoningLevelsSource)
		}
		card := createTestDiscussion(t, handler, cookie, "Manual Source")
		if levels := cardDetailReasoningLevels(t, handler, cookie, card.ID); strings.Join(levels, ",") != "low,high" {
			t.Fatalf("聊天未拿到手填档位: %v", levels)
		}
	})

	t.Run("provider", func(t *testing.T) {
		handler, _, _ := newHTTPIntegration(t)
		cookie := loginOwnerCookie(t, handler)
		upstream := newFakeReasoningUpstream(t,
			`{"data":[{"id":"declared-model","supported_reasoning_levels":["low","high"]}]}`)
		if saved := saveSingleRoute(t, handler, cookie, map[string]any{
			"id": uuid.NewString(), "enabled": true, "provider_type": "openai_compatible",
			"provider_base_url": upstream.baseURL(), "model": "declared-model",
		}); saved.Code != http.StatusOK {
			t.Fatalf("保存声明路由: %d %s", saved.Code, saved.Body.String())
		}
		route := reloadedRouteEcho(t, handler, cookie)
		if route.ReasoningLevelsSource != modelclient.ReasoningSourceProvider ||
			strings.Join(route.ReasoningLevels, ",") != "low,high" {
			t.Fatalf("上游真实声明未被保留: levels=%v source=%q",
				route.ReasoningLevels, route.ReasoningLevelsSource)
		}
		card := createTestDiscussion(t, handler, cookie, "Provider Source")
		if levels := cardDetailReasoningLevels(t, handler, cookie, card.ID); strings.Join(levels, ",") != "low,high" {
			t.Fatalf("聊天未拿到上游声明档位: %v", levels)
		}
	})

	t.Run("probe", func(t *testing.T) {
		handler, _, _ := newHTTPIntegration(t)
		cookie := loginOwnerCookie(t, handler)
		upstream := newFakeReasoningUpstream(t, `{"data":[{"id":"deepseek-v4.1-flash"}]}`)
		upstream.setChatProbeError(http.StatusBadRequest,
			`{"error":{"message":"reasoning level \"cycledock-probe\" is not supported, valid levels: low, medium, high"}}`)
		if saved := saveSingleRoute(t, handler, cookie, map[string]any{
			"id": uuid.NewString(), "enabled": true, "provider_type": "openai_compatible",
			"provider_base_url": upstream.baseURL(), "model": "deepseek-v4.1-flash",
			"reasoning_suffix_compatible": true,
		}); saved.Code != http.StatusOK {
			t.Fatalf("保存探测路由: %d %s", saved.Code, saved.Body.String())
		}
		route := reloadedRouteEcho(t, handler, cookie)
		if route.ReasoningLevelsSource != modelclient.ReasoningSourceProbe ||
			strings.Join(route.ReasoningLevels, ",") != "low,medium,high" {
			t.Fatalf("有效后缀探测结果未被保留: levels=%v source=%q",
				route.ReasoningLevels, route.ReasoningLevelsSource)
		}
		card := createTestDiscussion(t, handler, cookie, "Probe Source")
		if levels := cardDetailReasoningLevels(t, handler, cookie, card.ID); strings.Join(levels, ",") != "low,medium,high" {
			t.Fatalf("聊天未拿到探测档位: %v", levels)
		}
	})

	t.Run("unknown", func(t *testing.T) {
		handler, _, _ := newHTTPIntegration(t)
		cookie := loginOwnerCookie(t, handler)
		// 完全没有档位证据的普通路由：回显未知，聊天不给选择器，带档位发言被拒绝。
		upstream := newFakeReasoningUpstream(t, `{"data":[{"id":"plain-model"}]}`)
		if saved := saveSingleRoute(t, handler, cookie, map[string]any{
			"id": uuid.NewString(), "enabled": true, "provider_type": "openai_compatible",
			"provider_base_url": upstream.baseURL(), "model": "plain-model",
		}); saved.Code != http.StatusOK {
			t.Fatalf("保存普通路由: %d %s", saved.Code, saved.Body.String())
		}
		route := reloadedRouteEcho(t, handler, cookie)
		if len(route.ReasoningLevels) != 0 || route.ReasoningLevelsSource != "" {
			t.Fatalf("无证据路由应显示未知: levels=%v source=%q",
				route.ReasoningLevels, route.ReasoningLevelsSource)
		}
		card := createTestDiscussion(t, handler, cookie, "Unknown State")
		if levels := cardDetailReasoningLevels(t, handler, cookie, card.ID); len(levels) != 0 {
			t.Fatalf("未知路由不该给聊天选择器档位: %v", levels)
		}
		comment := doJSON(t, handler, http.MethodPost, "/api/v1/cards/"+card.ID+"/comments",
			map[string]any{"content": "hello", "dispatch_mode": "enqueue", "reasoning_effort": "high"},
			cookie, map[string]string{"Idempotency-Key": "unknown-state-send"})
		if comment.Code != http.StatusBadRequest {
			t.Fatalf("未知路由仍允许携带档位发言: %d %s", comment.Code, comment.Body.String())
		}
	})
}
