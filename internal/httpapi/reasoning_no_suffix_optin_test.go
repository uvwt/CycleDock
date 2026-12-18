package httpapi

// 设置页取消「模型名后缀档位」勾选后的行为：
// 普通 Chat Completions 路由只要有档位证据（手填或上游声明），不勾任何开关就能选档，
// 并按标准 reasoning_effort 字段下发、模型 ID 不变；旧的后缀配置重存后仍然兼容。

import (
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/modelclient"
)

func TestReasoningLevelsWithoutSuffixOptIn(t *testing.T) {
	t.Run("手填档位后无需勾选即可选档并按标准字段下发", func(t *testing.T) {
		handler, pool, _ := newHTTPIntegration(t)
		cookie := loginOwnerCookie(t, handler)
		// /models 只给模型 ID，不声明档位；测试也不配置后缀探测错误。
		upstream := newFakeReasoningUpstream(t, `{"data":[{"id":"deepseek-v4.1-flash"}]}`)
		routeID := uuid.NewString()

		saved := saveSingleRoute(t, handler, cookie, map[string]any{
			"id": routeID, "enabled": true, "provider_type": "openai_compatible",
			"provider_base_url": upstream.baseURL(), "model": "deepseek-v4.1-flash",
			"reasoning_effort": "", "reasoning_levels_manual": "low, medium, high",
		})
		if saved.Code != http.StatusOK {
			t.Fatalf("保存手填档位路由: %d %s", saved.Code, saved.Body.String())
		}
		var savedBody agentSettingsResponse
		decodeRecorder(t, saved, &savedBody)
		route := savedBody.Routes[0]
		if route.ReasoningSuffixCompatible {
			t.Fatalf("未勾选也不该被当成 CPA 后缀路由: %+v", route)
		}
		if got := route.ReasoningLevels; len(got) != 3 || got[0] != "low" || got[2] != "high" {
			t.Fatalf("回显档位 = %+v, want low/medium/high", got)
		}
		if route.ReasoningLevelsSource != modelclient.ReasoningSourceManual {
			t.Fatalf("档位来源 = %q, want manual", route.ReasoningLevelsSource)
		}
		if upstream.chatCalls() != 0 {
			t.Fatalf("没有后缀开关时不应发出探测请求，实际 %d 次", upstream.chatCalls())
		}

		// 重读设置也回显同一份手填档位。
		reloaded := doJSON(t, handler, http.MethodGet, "/api/v1/agent/settings", nil, cookie, nil)
		if reloaded.Code != http.StatusOK {
			t.Fatalf("读取设置: %d %s", reloaded.Code, reloaded.Body.String())
		}
		var reloadedBody agentSettingsResponse
		decodeRecorder(t, reloaded, &reloadedBody)
		if got := reloadedBody.Routes[0].ReasoningLevels; len(got) != 3 {
			t.Fatalf("重读档位 = %+v, want 3 个", got)
		}

		// 未选档位（默认）：请求不带 reasoning_effort，模型 ID 原样。
		stored := readStoredRouteReasoning(t, pool, routeID)
		if stored.delivery != modelclient.ReasoningDeliveryChatField {
			t.Fatalf("落库下发方式 = %q, want %q", stored.delivery, modelclient.ReasoningDeliveryChatField)
		}
		request := sendChatWithStoredRoute(t, upstream, stored, stored.effort)
		if got := request["model"]; got != "deepseek-v4.1-flash" {
			t.Fatalf("默认请求模型名 = %v, want deepseek-v4.1-flash", got)
		}
		if _, exists := request["reasoning_effort"]; exists {
			t.Fatalf("未选档位不应擅自带 reasoning_effort: %#v", request)
		}

		// 选「高」：仍不勾选，保存后按标准字段下发，模型 ID 不变。
		chosen := saveSingleRoute(t, handler, cookie, map[string]any{
			"id": routeID, "enabled": true, "provider_type": "openai_compatible",
			"provider_base_url": upstream.baseURL(), "model": "deepseek-v4.1-flash",
			"reasoning_effort": "high", "reasoning_levels_manual": "low, medium, high",
		})
		if chosen.Code != http.StatusOK {
			t.Fatalf("保存选档: %d %s", chosen.Code, chosen.Body.String())
		}
		stored = readStoredRouteReasoning(t, pool, routeID)
		if stored.effort != "high" || stored.delivery != modelclient.ReasoningDeliveryChatField {
			t.Fatalf("选档后落库 effort=%q delivery=%q", stored.effort, stored.delivery)
		}
		request = sendChatWithStoredRoute(t, upstream, stored, stored.effort)
		if got := request["model"]; got != "deepseek-v4.1-flash" {
			t.Fatalf("选档后模型名 = %v, want deepseek-v4.1-flash（不得拼后缀）", got)
		}
		if got := request["reasoning_effort"]; got != "high" {
			t.Fatalf("选档后 reasoning_effort = %v, want high", got)
		}

		// 聊天侧选档与设置页一致：不依赖任何后缀开关。
		card := createTestDiscussion(t, handler, cookie, "Reasoning No Opt-In")
		body := setCardEffort(t, handler, cookie, card.ID, "high")
		if body["preferred_reasoning_effort"] != "high" {
			t.Fatalf("会话选档回显 = %v, want high", body["preferred_reasoning_effort"])
		}
	})

	t.Run("旧后缀配置重存不带开关时保持后缀下发且不重复拼接", func(t *testing.T) {
		handler, pool, _ := newHTTPIntegration(t)
		cookie := loginOwnerCookie(t, handler)
		upstream := newFakeReasoningUpstream(t, `{"data":[{"id":"gpt-6.3-astra"}]}`)
		routeID := uuid.NewString()

		// 旧配置：模型名里手写后缀。
		legacy := saveSingleRoute(t, handler, cookie, map[string]any{
			"id": routeID, "enabled": true, "provider_type": "openai_compatible",
			"provider_base_url": upstream.baseURL(), "model": "gpt-6.3-astra(high)",
			"reasoning_levels_manual": "low, medium, high",
		})
		if legacy.Code != http.StatusOK {
			t.Fatalf("保存旧后缀路由: %d %s", legacy.Code, legacy.Body.String())
		}
		stored := readStoredRouteReasoning(t, pool, routeID)
		if stored.delivery != modelclient.ReasoningDeliveryModelSuffix {
			t.Fatalf("旧后缀路由落库下发方式 = %q, want model_suffix", stored.delivery)
		}

		// 新前端重存：提交拆分后的基础模型与档位，不带 reasoning_suffix_compatible。
		resaved := saveSingleRoute(t, handler, cookie, map[string]any{
			"id": routeID, "enabled": true, "provider_type": "openai_compatible",
			"provider_base_url": upstream.baseURL(), "model": "gpt-6.3-astra",
			"reasoning_effort": "high", "reasoning_levels_manual": "low, medium, high",
		})
		if resaved.Code != http.StatusOK {
			t.Fatalf("重存旧后缀路由: %d %s", resaved.Code, resaved.Body.String())
		}
		var resavedBody agentSettingsResponse
		decodeRecorder(t, resaved, &resavedBody)
		if !resavedBody.Routes[0].ReasoningSuffixCompatible {
			t.Fatalf("重存后丢了后缀兼容性: %+v", resavedBody.Routes[0])
		}
		stored = readStoredRouteReasoning(t, pool, routeID)
		if stored.model != "gpt-6.3-astra" || stored.delivery != modelclient.ReasoningDeliveryModelSuffix {
			t.Fatalf("重存后落库 model=%q delivery=%q", stored.model, stored.delivery)
		}
		request := sendChatWithStoredRoute(t, upstream, stored, stored.effort)
		if got := request["model"]; got != "gpt-6.3-astra(high)" {
			t.Fatalf("重存后模型名 = %v, want gpt-6.3-astra(high)（只拼一次）", got)
		}
		if _, exists := request["reasoning_effort"]; exists {
			t.Fatalf("后缀方式不应同时带 reasoning_effort: %#v", request)
		}
	})
}
