package httpapi

// 思考强度的保存、回显与拒绝路径。
// 上游能力用内置受控表里已确认的 CPA 模型 gpt-6.3-astra 验证，不依赖联网目录。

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

	saved := saveSingleRoute(t, handler, cookie, map[string]any{
		"id": routeID, "enabled": true, "provider_type": "openai_compatible",
		"provider_base_url": "http://127.0.0.1:18090/v1", "model": "gpt-6.3-astra",
		"reasoning_effort": "high", "reasoning_suffix_compatible": true,
	})
	if saved.Code != http.StatusOK {
		t.Fatalf("save route: %d %s", saved.Code, saved.Body.String())
	}
	var savedBody agentSettingsResponse
	decodeRecorder(t, saved, &savedBody)
	if len(savedBody.Routes) != 1 {
		t.Fatalf("routes=%+v", savedBody.Routes)
	}
	route := savedBody.Routes[0]
	if route.Model != "gpt-6.3-astra" || route.ReasoningEffort != "high" {
		t.Fatalf("unexpected route echo: model=%q effort=%q", route.Model, route.ReasoningEffort)
	}
	if !hasReasoningLevel(route.ReasoningLevels, "high") {
		t.Fatalf("expected long-lived capability levels, got %+v", route.ReasoningLevels)
	}
	if route.ReasoningLevelsSource != modelclient.ReasoningSourceBuiltin {
		t.Fatalf("levels source=%q", route.ReasoningLevelsSource)
	}

	// 重新加载：GET 也必须回显同一个档位，避免界面显示“跟随模型默认”。
	reloaded := doJSON(t, handler, http.MethodGet, "/api/v1/agent/settings", nil, cookie, nil)
	if reloaded.Code != http.StatusOK {
		t.Fatalf("reload settings: %d %s", reloaded.Code, reloaded.Body.String())
	}
	var reloadedBody agentSettingsResponse
	decodeRecorder(t, reloaded, &reloadedBody)
	if len(reloadedBody.Routes) != 1 || reloadedBody.Routes[0].ReasoningEffort != "high" {
		t.Fatalf("reload did not keep reasoning effort: %+v", reloadedBody.Routes)
	}

	// 清除档位：回到跟随模型默认，模型名不变。
	cleared := saveSingleRoute(t, handler, cookie, map[string]any{
		"id": routeID, "enabled": true, "provider_type": "openai_compatible",
		"provider_base_url": "http://127.0.0.1:18090/v1", "model": "gpt-6.3-astra",
		"reasoning_effort": "", "reasoning_suffix_compatible": true,
	})
	if cleared.Code != http.StatusOK {
		t.Fatalf("clear effort: %d %s", cleared.Code, cleared.Body.String())
	}
	var clearedBody agentSettingsResponse
	decodeRecorder(t, cleared, &clearedBody)
	if len(clearedBody.Routes) != 1 || clearedBody.Routes[0].ReasoningEffort != "" {
		t.Fatalf("effort was not cleared: %+v", clearedBody.Routes)
	}
	if clearedBody.Routes[0].Model != "gpt-6.3-astra" {
		t.Fatalf("model name changed on clear: %q", clearedBody.Routes[0].Model)
	}
}

func TestAgentSettingsReasoningEffortLegacySuffix(t *testing.T) {
	handler, _, _ := newHTTPIntegration(t)
	cookie := loginOwnerCookie(t, handler)

	// 旧配置里手写的后缀被识别成基础模型 + 档位，回显时不再带括号。
	legacy := saveSingleRoute(t, handler, cookie, map[string]any{
		"id": uuid.NewString(), "enabled": true, "provider_type": "openai_compatible",
		"provider_base_url": "http://127.0.0.1:18090/v1", "model": "gpt-6.3-astra(high)",
	})
	if legacy.Code != http.StatusOK {
		t.Fatalf("save legacy suffix: %d %s", legacy.Code, legacy.Body.String())
	}
	var legacyBody agentSettingsResponse
	decodeRecorder(t, legacy, &legacyBody)
	if len(legacyBody.Routes) != 1 {
		t.Fatalf("routes=%+v", legacyBody.Routes)
	}
	if legacyBody.Routes[0].Model != "gpt-6.3-astra" || legacyBody.Routes[0].ReasoningEffort != "high" {
		t.Fatalf("legacy suffix not normalized: model=%q effort=%q",
			legacyBody.Routes[0].Model, legacyBody.Routes[0].ReasoningEffort)
	}

	// 其它含括号的自定义模型名不能被拆开。
	custom := saveSingleRoute(t, handler, cookie, map[string]any{
		"id": uuid.NewString(), "enabled": true, "provider_type": "openai_compatible",
		"provider_base_url": "http://127.0.0.1:18090/v1", "model": "gpt-5(2024-06)",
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

	// 没有能力证据的普通模型不接受档位，避免把不支持的等级当成已生效。
	unsupportedModel := saveSingleRoute(t, handler, cookie, map[string]any{
		"id": uuid.NewString(), "enabled": true, "provider_type": "openai_compatible",
		"provider_base_url": "http://127.0.0.1:18090/v1", "model": "some-other-model",
		"reasoning_effort": "high",
	})
	if unsupportedModel.Code != http.StatusBadRequest {
		t.Fatalf("unsupported model accepted: %d %s", unsupportedModel.Code, unsupportedModel.Body.String())
	}
	if !strings.Contains(unsupportedModel.Body.String(), "unsupported_reasoning_effort") {
		t.Fatalf("unexpected error body: %s", unsupportedModel.Body.String())
	}

	// 已知模型也不接受标准档位之外的取值。
	unknownLevel := saveSingleRoute(t, handler, cookie, map[string]any{
		"id": uuid.NewString(), "enabled": true, "provider_type": "openai_compatible",
		"provider_base_url": "http://127.0.0.1:18090/v1", "model": "gpt-6.3-astra",
		"reasoning_effort": "turbo", "reasoning_suffix_compatible": true,
	})
	if unknownLevel.Code != http.StatusBadRequest {
		t.Fatalf("unknown level accepted: %d %s", unknownLevel.Code, unknownLevel.Body.String())
	}
}
