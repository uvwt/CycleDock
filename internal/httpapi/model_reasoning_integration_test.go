package httpapi

// 思考强度的保存、回显与拒绝路径。
// 上游能力只用两种真实证据验证：模拟上游 /models 的档位声明，或 CPA 风格的
// “非法后缀 → 4xx 明确列出合法档位”探测；不再依赖任何按模型名硬编码的内置表。

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/modelclient"
)

func loginOwnerCookie(t *testing.T, handler http.Handler) *http.Cookie {
	t.Helper()
	login := doJSON(t, handler, http.MethodPost, "/api/v1/auth/login", map[string]any{
		"password": httpIntegrationPassword,
	}, nil, nil)
	if login.Code != http.StatusOK {
		t.Fatalf("login status=%d body=%s", login.Code, login.Body.String())
	}
	return responseCookie(t, login, sessionCookieName)
}

func hasReasoningLevel(levels []string, want string) bool {
	for _, level := range levels {
		if level == want {
			return true
		}
	}
	return false
}

func saveSingleRoute(t *testing.T, handler http.Handler, cookie *http.Cookie, route map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	return doJSON(t, handler, http.MethodPut, "/api/v1/agent/settings", map[string]any{
		"routes":              []map[string]any{route},
		"system_instructions": "",
	}, cookie, nil)
}

func TestAgentSettingsReasoningEffortRoundTrip(t *testing.T) {
	handler, _, _ := newHTTPIntegration(t)
	cookie := loginOwnerCookie(t, handler)
	routeID := uuid.NewString()
	// 模拟 CPA：/models 只给模型 ID，档位只在后缀非法时用 4xx 明确列出。
	upstream := newFakeReasoningUpstream(t, `{"data":[{"id":"deepseek-v4.1-flash"}]}`)
	upstream.setChatProbeError(http.StatusBadRequest,
		`{"error":{"message":"reasoning level \"cycledock-probe\" is not supported, valid levels: low, medium, high"}}`)
	routeBody := map[string]any{
		"id": routeID, "enabled": true, "provider_type": "openai_compatible",
		"provider_base_url": upstream.baseURL(), "model": "deepseek-v4.1-flash",
		"reasoning_effort": "high", "reasoning_suffix_compatible": true,
	}

	saved := saveSingleRoute(t, handler, cookie, routeBody)
	if saved.Code != http.StatusOK {
		t.Fatalf("save route: %d %s", saved.Code, saved.Body.String())
	}
	var savedBody agentSettingsResponse
	decodeRecorder(t, saved, &savedBody)
	if len(savedBody.Routes) != 1 {
		t.Fatalf("routes=%+v", savedBody.Routes)
	}
	route := savedBody.Routes[0]
	if route.Model != "deepseek-v4.1-flash" || route.ReasoningEffort != "high" {
		t.Fatalf("unexpected route echo: model=%q effort=%q", route.Model, route.ReasoningEffort)
	}
	if len(route.ReasoningLevels) != 3 || !hasReasoningLevel(route.ReasoningLevels, "high") {
		t.Fatalf("expected probe-detected levels, got %+v", route.ReasoningLevels)
	}
	if route.ReasoningLevelsSource != modelclient.ReasoningSourceProbe {
		t.Fatalf("levels source=%q", route.ReasoningLevelsSource)
	}

	// 重新加载：GET 也必须回显同一批档位，避免界面显示“未知/不支持”。
	reloaded := doJSON(t, handler, http.MethodGet, "/api/v1/agent/settings", nil, cookie, nil)
	if reloaded.Code != http.StatusOK {
		t.Fatalf("reload settings: %d %s", reloaded.Code, reloaded.Body.String())
	}
	var reloadedBody agentSettingsResponse
	decodeRecorder(t, reloaded, &reloadedBody)
	if len(reloadedBody.Routes) != 1 {
		t.Fatalf("reload routes=%+v", reloadedBody.Routes)
	}
	if reloadedBody.Routes[0].ReasoningEffort != "high" ||
		len(reloadedBody.Routes[0].ReasoningLevels) != 3 ||
		reloadedBody.Routes[0].ReasoningLevelsSource != modelclient.ReasoningSourceProbe {
		t.Fatalf("reload did not keep probe levels: %+v", reloadedBody.Routes[0])
	}

	// 手填优先于自动：手填 low/high/max 后实际生效档位换成手填那份。
	manualBody := map[string]any{
		"id": routeID, "enabled": true, "provider_type": "openai_compatible",
		"provider_base_url": upstream.baseURL(), "model": "deepseek-v4.1-flash",
		"reasoning_effort": "max", "reasoning_suffix_compatible": true,
		"reasoning_levels_manual": "MAX, low , high,low",
	}
	manual := saveSingleRoute(t, handler, cookie, manualBody)
	if manual.Code != http.StatusOK {
		t.Fatalf("save manual levels: %d %s", manual.Code, manual.Body.String())
	}
	var manualSaved agentSettingsResponse
	decodeRecorder(t, manual, &manualSaved)
	manualRoute := manualSaved.Routes[0]
	if manualRoute.ReasoningLevelsSource != modelclient.ReasoningSourceManual {
		t.Fatalf("manual source=%q", manualRoute.ReasoningLevelsSource)
	}
	if got, want := strings.Join(manualRoute.ReasoningLevels, ","), "low,high,max"; got != want {
		t.Fatalf("manual levels=%q want %q（应按标准顺序去重）", got, want)
	}
	if len(manualRoute.ReasoningLevelsManual) != 3 {
		t.Fatalf("manual echo=%+v", manualRoute.ReasoningLevelsManual)
	}

	// 清空手填：回到自动探测结果，而不是变成“没有档位”。
	clearBody := map[string]any{
		"id": routeID, "enabled": true, "provider_type": "openai_compatible",
		"provider_base_url": upstream.baseURL(), "model": "deepseek-v4.1-flash",
		"reasoning_effort": "", "reasoning_suffix_compatible": true,
		"reasoning_levels_manual": "",
	}
	cleared := saveSingleRoute(t, handler, cookie, clearBody)
	if cleared.Code != http.StatusOK {
		t.Fatalf("clear manual levels: %d %s", cleared.Code, cleared.Body.String())
	}
	var clearedBody agentSettingsResponse
	decodeRecorder(t, cleared, &clearedBody)
	clearedRoute := clearedBody.Routes[0]
	if clearedRoute.ReasoningEffort != "" || len(clearedRoute.ReasoningLevelsManual) != 0 {
		t.Fatalf("manual levels were not cleared: %+v", clearedRoute)
	}
	if len(clearedRoute.ReasoningLevels) != 3 || clearedRoute.ReasoningLevelsSource != modelclient.ReasoningSourceProbe {
		t.Fatalf("cleared manual did not fall back to probe levels: %+v", clearedRoute)
	}
}

func TestAgentSettingsReasoningEffortLegacySuffix(t *testing.T) {
	handler, _, _ := newHTTPIntegration(t)
	cookie := loginOwnerCookie(t, handler)
	upstream := newFakeReasoningUpstream(t, `{"data":[{"id":"deepseek-v4.1-flash"}]}`)
	upstream.setChatProbeError(http.StatusBadRequest,
		`{"error":{"message":"reasoning level \"cycledock-probe\" is not supported, valid levels: low, medium, high"}}`)

	// 旧配置里手写的后缀被识别成基础模型 + 档位，回显时不再带括号。
	legacy := saveSingleRoute(t, handler, cookie, map[string]any{
		"id": uuid.NewString(), "enabled": true, "provider_type": "openai_compatible",
		"provider_base_url": upstream.baseURL(), "model": "deepseek-v4.1-flash(high)",
	})
	if legacy.Code != http.StatusOK {
		t.Fatalf("save legacy suffix: %d %s", legacy.Code, legacy.Body.String())
	}
	var legacyBody agentSettingsResponse
	decodeRecorder(t, legacy, &legacyBody)
	if len(legacyBody.Routes) != 1 {
		t.Fatalf("routes=%+v", legacyBody.Routes)
	}
	legacyRoute := legacyBody.Routes[0]
	if legacyRoute.Model != "deepseek-v4.1-flash" || legacyRoute.ReasoningEffort != "high" {
		t.Fatalf("legacy suffix not normalized: model=%q effort=%q",
			legacyRoute.Model, legacyRoute.ReasoningEffort)
	}
	if !legacyRoute.ReasoningSuffixCompatible {
		t.Fatalf("legacy suffix route should stay suffix compatible: %+v", legacyRoute)
	}

	// 其它含括号的自定义模型名不能被拆开，也不能凭空得到档位。
	custom := saveSingleRoute(t, handler, cookie, map[string]any{
		"id": uuid.NewString(), "enabled": true, "provider_type": "openai_compatible",
		"provider_base_url": upstream.baseURL(), "model": "gpt-5(2024-06)",
	})
	if custom.Code != http.StatusOK {
		t.Fatalf("save custom parenthesized model: %d %s", custom.Code, custom.Body.String())
	}
	var customBody agentSettingsResponse
	decodeRecorder(t, custom, &customBody)
	if len(customBody.Routes) != 1 || customBody.Routes[0].Model != "gpt-5(2024-06)" {
		t.Fatalf("custom model name was rewritten: %+v", customBody.Routes)
	}
	if customBody.Routes[0].ReasoningEffort != "" || customBody.Routes[0].ReasoningLevels != nil {
		t.Fatalf("custom model should stay without capability: %+v", customBody.Routes[0])
	}
}

func TestAgentSettingsReasoningEffortRejectsUnsupported(t *testing.T) {
	handler, _, _ := newHTTPIntegration(t)
	cookie := loginOwnerCookie(t, handler)
	upstream := newFakeReasoningUpstream(t, `{"data":[{"id":"deepseek-v4.1-flash"}]}`)

	// 没有能力证据的普通模型不接受档位，避免把不支持的等级当成已生效。
	unsupportedModel := saveSingleRoute(t, handler, cookie, map[string]any{
		"id": uuid.NewString(), "enabled": true, "provider_type": "openai_compatible",
		"provider_base_url": upstream.baseURL(), "model": "some-other-model",
		"reasoning_effort": "high",
	})
	if unsupportedModel.Code != http.StatusBadRequest {
		t.Fatalf("unsupported model accepted: %d %s", unsupportedModel.Code, unsupportedModel.Body.String())
	}
	if !strings.Contains(unsupportedModel.Body.String(), "unsupported_reasoning_effort") {
		t.Fatalf("unexpected error body: %s", unsupportedModel.Body.String())
	}

	// 非标准档位一律拒绝。
	unknownLevel := saveSingleRoute(t, handler, cookie, map[string]any{
		"id": uuid.NewString(), "enabled": true, "provider_type": "openai_compatible",
		"provider_base_url": upstream.baseURL(), "model": "deepseek-v4.1-flash",
		"reasoning_effort": "turbo", "reasoning_suffix_compatible": true,
	})
	if unknownLevel.Code != http.StatusBadRequest {
		t.Fatalf("unknown level accepted: %d %s", unknownLevel.Code, unknownLevel.Body.String())
	}

	// 手填里出现非标准档位时整单拒绝，不能静默丢弃。
	badManual := saveSingleRoute(t, handler, cookie, map[string]any{
		"id": uuid.NewString(), "enabled": true, "provider_type": "openai_compatible",
		"provider_base_url": upstream.baseURL(), "model": "deepseek-v4.1-flash",
		"reasoning_suffix_compatible": true, "reasoning_levels_manual": "low, turbo",
	})
	if badManual.Code != http.StatusBadRequest {
		t.Fatalf("bad manual levels accepted: %d %s", badManual.Code, badManual.Body.String())
	}
	if !strings.Contains(badManual.Body.String(), "invalid_reasoning_levels") {
		t.Fatalf("unexpected manual error body: %s", badManual.Body.String())
	}

	// 探测失败不是“不支持”：配置照常保存，档位留空等用户手填。
	upstream.setChatProbeError(http.StatusInternalServerError, `{"error":{"message":"upstream exploded"}}`)
	probeFailed := saveSingleRoute(t, handler, cookie, map[string]any{
		"id": uuid.NewString(), "enabled": true, "provider_type": "openai_compatible",
		"provider_base_url": upstream.baseURL(), "model": "deepseek-v4.1-flash",
		"reasoning_suffix_compatible": true,
	})
	if probeFailed.Code != http.StatusOK {
		t.Fatalf("probe failure blocked saving: %d %s", probeFailed.Code, probeFailed.Body.String())
	}
	var probeFailedBody agentSettingsResponse
	decodeRecorder(t, probeFailed, &probeFailedBody)
	if len(probeFailedBody.Routes) != 1 || len(probeFailedBody.Routes[0].ReasoningLevels) != 0 {
		t.Fatalf("probe failure should leave levels unknown: %+v", probeFailedBody.Routes)
	}
}
