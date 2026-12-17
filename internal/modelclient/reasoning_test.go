package modelclient

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"
)

// startCaptureUpstream 启动一个假上游：记录最近一次请求体，并按传输协议返回最小成功响应。
func startCaptureUpstream(t *testing.T, transport Transport) (string, *map[string]any) {
	t.Helper()
	captured := &map[string]any{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		decoded := map[string]any{}
		if err := json.NewDecoder(r.Body).Decode(&decoded); err != nil {
			t.Errorf("decode request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		*captured = decoded
		if transport == TransportResponses {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintln(w, `data: {"type":"response.output_text.delta","delta":"ok"}`)
			fmt.Fprintln(w, `data: {"type":"response.completed","response":{"output":[]}}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   "upstream-model",
			"choices": []map[string]any{{"message": map[string]any{"role": "assistant", "content": "ok"}}},
		})
	}))
	t.Cleanup(server.Close)
	return server.URL, captured
}

func TestChatCompletionsReasoningSuffix(t *testing.T) {
	tests := []struct {
		name     string
		model    string
		effort   string
		delivery string
		wantName string
	}{
		{
			name:     "跟随模型默认时不改模型名",
			model:    "gpt-6.3-astra",
			wantName: "gpt-6.3-astra",
		},
		{
			name:     "显式档位拼成已验证的后缀",
			model:    "gpt-6.3-astra",
			effort:   "high",
			delivery: ReasoningDeliveryModelSuffix,
			wantName: "gpt-6.3-astra(high)",
		},
		{
			name:     "清空档位后回到原模型名",
			model:    "gpt-6.3-astra",
			effort:   "",
			delivery: ReasoningDeliveryModelSuffix,
			wantName: "gpt-6.3-astra",
		},
		{
			// 存量路由还没落库 delivery：模型名里的手写后缀本身就是证据。
			name:     "历史后缀配置只生成一次后缀",
			model:    "gpt-6.3-astra(high)",
			wantName: "gpt-6.3-astra(high)",
		},
		{
			name:     "历史后缀配置改档后只带新档位",
			model:    "gpt-6.3-astra(high)",
			effort:   "max",
			wantName: "gpt-6.3-astra(max)",
		},
		{
			name:     "没有能力证据的模型不改写模型名",
			model:    "generic-compatible-model",
			effort:   "low",
			wantName: "generic-compatible-model",
		},
		{
			name:     "普通含括号的自定义模型名不被拆分",
			model:    "gpt-5(2024-06)",
			wantName: "gpt-5(2024-06)",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			baseURL, captured := startCaptureUpstream(t, TransportChatCompletions)
			client := NewWithHTTPClient(http.DefaultClient)
			_, err := client.Complete(context.Background(), Config{
				BaseURL:           baseURL,
				Model:             test.model,
				Timeout:           time.Second,
				ReasoningEffort:   test.effort,
				ReasoningDelivery: test.delivery,
			}, []Message{{Role: "user", Content: "hi"}}, nil)
			if err != nil {
				t.Fatalf("Complete: %v", err)
			}
			// 打印实际发给上游的请求体，Review 里的请求样例直接取自这里。
			if encoded, err := json.Marshal(*captured); err == nil {
				t.Logf("upstream request: %s", encoded)
			}
			if got := (*captured)["model"]; got != test.wantName {
				t.Fatalf("request model = %v, want %q", got, test.wantName)
			}
			// Chat Completions 不能用 reasoning 扩展字段表达档位，档位只能体现在模型名上。
			if _, exists := (*captured)["reasoning"]; exists {
				t.Fatalf("chat completions request must not include reasoning field: %#v", *captured)
			}
			if _, exists := (*captured)["reasoning_effort"]; exists {
				t.Fatalf("chat completions request must not include reasoning_effort field: %#v", *captured)
			}
		})
	}
}

func TestResponsesReasoningEffortField(t *testing.T) {
	tests := []struct {
		name       string
		model      string
		effort     string
		wantModel  string
		wantEffort any
	}{
		{
			name:      "跟随模型默认时不发 reasoning",
			model:     "gpt-6.3-astra",
			wantModel: "gpt-6.3-astra",
		},
		{
			name:       "显式档位写入 reasoning.effort",
			model:      "gpt-6.3-astra",
			effort:     "high",
			wantModel:  "gpt-6.3-astra",
			wantEffort: "high",
		},
		{
			name:       "历史后缀配置回填 reasoning.effort 且模型名去掉后缀",
			model:      "gpt-6.3-astra(high)",
			wantModel:  "gpt-6.3-astra",
			wantEffort: "high",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			baseURL, captured := startCaptureUpstream(t, TransportResponses)
			client := NewWithHTTPClient(http.DefaultClient)
			_, err := client.Complete(context.Background(), Config{
				BaseURL:         baseURL,
				Model:           test.model,
				Timeout:         time.Second,
				Transport:       TransportResponses,
				ReasoningEffort: test.effort,
			}, []Message{{Role: "user", Content: "hi"}}, nil)
			if err != nil {
				t.Fatalf("Complete: %v", err)
			}
			if encoded, err := json.Marshal(*captured); err == nil {
				t.Logf("upstream request: %s", encoded)
			}
			if got := (*captured)["model"]; got != test.wantModel {
				t.Fatalf("request model = %v, want %q", got, test.wantModel)
			}
			reasoning, hasReasoning := (*captured)["reasoning"].(map[string]any)
			if test.wantEffort == nil {
				if hasReasoning {
					t.Fatalf("expected reasoning to be omitted, got %#v", reasoning)
				}
				return
			}
			if !hasReasoning || reasoning["effort"] != test.wantEffort {
				t.Fatalf("reasoning.effort = %#v, want %v", (*captured)["reasoning"], test.wantEffort)
			}
		})
	}
}

// TestResolveReasoningProfileUsesOnlyExplicitEvidence 覆盖内置模型名档位表退休后的判定：
// 没有上游声明、没有可用的后缀探测、也没有手填时，任何模型名都拿不到档位。
func TestResolveReasoningProfileUsesOnlyExplicitEvidence(t *testing.T) {
	tests := []struct {
		name         string
		input        ReasoningProfileInput
		wantLevels   []string
		wantSource   string
		wantManual   []string
		wantDelivery string
	}{
		{
			name: "上游声明的档位按标准顺序整理并丢弃模式类取值",
			input: ReasoningProfileInput{
				Transport:      TransportChatCompletions,
				ModelID:        "some-thinking-model",
				ProviderLevels: []string{"HIGH", " low ", "ultra", "persistent"},
				ProviderKnown:  true,
			},
			wantLevels:   []string{"low", "high"},
			wantSource:   ReasoningSourceProvider,
			wantDelivery: ReasoningDeliveryChatField,
		},
		{
			name: "确认后缀兼容但没有任何探测证据时仍为未知，不按模型名补表",
			input: ReasoningProfileInput{
				Transport:        TransportChatCompletions,
				ModelID:          "gpt-6.3-astra",
				SuffixCompatible: true,
			},
			wantDelivery: ReasoningDeliveryModelSuffix,
		},
		{
			name: "后缀探测明确列出的档位是合法证据",
			input: ReasoningProfileInput{
				Transport:        TransportChatCompletions,
				ModelID:          "deepseek-v4.1-flash",
				SuffixCompatible: true,
				ProbeLevels:      []string{"low", "medium", "high"},
			},
			wantLevels:   []string{"low", "medium", "high"},
			wantSource:   ReasoningSourceProbe,
			wantDelivery: ReasoningDeliveryModelSuffix,
		},
		{
			name: "手填档位优先于上游声明，并决定下发方式",
			input: ReasoningProfileInput{
				Transport:      TransportChatCompletions,
				ModelID:        "deepseek-v4.1-flash",
				ProviderLevels: []string{"low", "medium"},
				ProviderKnown:  true,
				ManualLevels:   []string{"MAX", " low"},
			},
			wantLevels:   []string{"low", "medium"},
			wantSource:   ReasoningSourceProvider,
			wantManual:   []string{"low", "max"},
			wantDelivery: ReasoningDeliveryChatField,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			profile := ResolveReasoningProfile(test.input)
			if !reflect.DeepEqual(profile.Levels, test.wantLevels) {
				t.Fatalf("levels = %#v, want %#v", profile.Levels, test.wantLevels)
			}
			if profile.Source != test.wantSource {
				t.Fatalf("source = %q, want %q", profile.Source, test.wantSource)
			}
			if !reflect.DeepEqual(profile.Manual, test.wantManual) {
				t.Fatalf("manual = %#v, want %#v", profile.Manual, test.wantManual)
			}
			if profile.Delivery != test.wantDelivery {
				t.Fatalf("delivery = %q, want %q", profile.Delivery, test.wantDelivery)
			}
		})
	}
}

// TestResolveReasoningProfilePairsCapabilityWithDelivery 覆盖保存路径的证据判定：
// 能力（有哪些档位）和下发方式（怎么传下去）必须成对给出，且“探测失败”与
// “确认不支持”要区分开——前者可沿用旧结论，后者必须作废旧授权。
func TestResolveReasoningProfilePairsCapabilityWithDelivery(t *testing.T) {
	priorThreeLevels := RouteReasoningPrior{
		Model:     "gpt-6.3-astra",
		BaseURL:   "https://llm.example.com/v1",
		Transport: TransportChatCompletions,
		Delivery:  ReasoningDeliveryChatField,
		Levels:    []string{"low", "medium", "high"},
		Source:    ReasoningSourceProvider,
	}
	tests := []struct {
		name         string
		input        ReasoningProfileInput
		wantLevels   []string
		wantSource   string
		wantDelivery string
	}{
		{
			name: "上游声明档位：直接采用并按字段下发",
			input: ReasoningProfileInput{
				Transport:      TransportChatCompletions,
				ModelID:        "gpt-6.3-astra",
				ProviderLevels: []string{"low", "high"},
				ProviderKnown:  true,
			},
			wantLevels:   []string{"low", "high"},
			wantSource:   ReasoningSourceProvider,
			wantDelivery: ReasoningDeliveryChatField,
		},
		{
			name: "目录读到了但确实没声明：确认不支持，不沿用旧结论",
			input: ReasoningProfileInput{
				Transport:       TransportChatCompletions,
				ModelID:         "gpt-6.3-astra",
				ProviderKnown:   true,
				Prior:           priorThreeLevels,
				PriorApplicable: true,
			},
		},
		{
			name: "目录不可用且同服务同协议：能力与下发方式成对沿用",
			input: ReasoningProfileInput{
				Transport:       TransportChatCompletions,
				ModelID:         "gpt-6.3-astra",
				Prior:           priorThreeLevels,
				PriorApplicable: true,
			},
			wantLevels:   []string{"low", "medium", "high"},
			wantSource:   ReasoningSourceProvider,
			wantDelivery: ReasoningDeliveryChatField,
		},
		{
			name: "目录不可用但换了服务商：旧结论作废",
			input: ReasoningProfileInput{
				Transport:       TransportChatCompletions,
				ModelID:         "gpt-6.3-astra",
				Prior:           priorThreeLevels,
				PriorApplicable: false,
			},
		},
		{
			name: "已退休内置表的旧快照不再作为能力证据",
			input: ReasoningProfileInput{
				Transport: TransportChatCompletions,
				ModelID:   "gpt-6.3-astra",
				Prior: RouteReasoningPrior{
					Model:     "gpt-6.3-astra",
					BaseURL:   "https://llm.example.com/v1",
					Transport: TransportChatCompletions,
					Delivery:  ReasoningDeliveryModelSuffix,
					Levels:    []string{"low", "medium", "high", "xhigh", "max"},
					Source:    legacyReasoningSourceBuiltin,
				},
				PriorApplicable: true,
			},
		},
		{
			name: "Responses 协议始终用正式字段",
			input: ReasoningProfileInput{
				Transport: TransportResponses,
				ModelID:   "gpt-5.4",
			},
			wantDelivery: ReasoningDeliveryResponsesField,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			profile := ResolveReasoningProfile(test.input)
			if !reflect.DeepEqual(profile.Levels, test.wantLevels) {
				t.Fatalf("levels = %#v, want %#v", profile.Levels, test.wantLevels)
			}
			if profile.Source != test.wantSource {
				t.Fatalf("source = %q, want %q", profile.Source, test.wantSource)
			}
			if profile.Delivery != test.wantDelivery {
				t.Fatalf("delivery = %q, want %q", profile.Delivery, test.wantDelivery)
			}
		})
	}
}

func TestSupportsReasoningLevelRejectsUnknownLevel(t *testing.T) {
	cpaLevels := []string{"low", "medium", "high", "xhigh", "max"}
	if SupportsReasoningLevel(nil, "high") {
		t.Fatal("没有档位能力时不应接受任何档位")
	}
	if SupportsReasoningLevel(cpaLevels, "turbo") {
		t.Fatal("非标准档位不应通过校验")
	}
	if !SupportsReasoningLevel(cpaLevels, " XHIGH ") {
		t.Fatal("标准档位应通过校验（大小写与空白应被归一化）")
	}
}

func TestListModelsExposesReasoningLevels(t *testing.T) {
	baseURL := startCatalogServer(t, `{"data":[
		{"id":"proxy-thinking-model","thinking":{"levels":["low","high","ultra"]}},
		{"id":"gpt-6.3-astra"},
		{"id":"plain-model"}
	]}`)

	models, err := New().ListModels(context.Background(), Config{BaseURL: baseURL})
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}

	byID := make(map[string]ModelInfo, len(models))
	for _, model := range models {
		byID[model.ID] = model
	}
	if levels := byID["proxy-thinking-model"].ReasoningLevels; !reflect.DeepEqual(levels, []string{"low", "high"}) {
		t.Fatalf("上游声明档位 = %#v, want [low high]", levels)
	}
	if source := byID["proxy-thinking-model"].ReasoningLevelsSource; source != ReasoningSourceProvider {
		t.Fatalf("上游声明档位来源 = %q, want %q", source, ReasoningSourceProvider)
	}
	// 同名模型只在 /models 里出现、没有任何档位声明时，目录也不得凭模型 ID 回填受控表，
	// 否则普通 OpenAI 兼容服务会凭空多出 CPA 的五档。
	if levels := byID["gpt-6.3-astra"].ReasoningLevels; len(levels) != 0 {
		t.Fatalf("未声明档位的同名模型不应带档位, got %#v", levels)
	}
	if source := byID["gpt-6.3-astra"].ReasoningLevelsSource; source != "" {
		t.Fatalf("未声明档位的同名模型来源 = %q, want 空", source)
	}
	if levels := byID["plain-model"].ReasoningLevels; len(levels) != 0 {
		t.Fatalf("普通模型不应带档位, got %#v", levels)
	}
}

func TestChatCompletionsUsesProviderDeclaredReasoningLevels(t *testing.T) {
	// 同一个上游同时提供 /models 能力声明与 /chat/completions，验证目录声明能驱动真实请求改写。
	captured := &map[string]any{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"data":[{"id":"proxy-thinking-model","thinking":{"levels":["low","high"]}}]}`)
		case "/chat/completions":
			decoded := map[string]any{}
			if err := json.NewDecoder(r.Body).Decode(&decoded); err != nil {
				t.Errorf("decode request: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			*captured = decoded
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{"message": map[string]any{"role": "assistant", "content": "ok"}}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	client := NewWithHTTPClient(http.DefaultClient)
	if _, err := client.ListModels(context.Background(), Config{BaseURL: server.URL}); err != nil {
		t.Fatalf("ListModels: %v", err)
	}

	// 声明了档位的普通 OpenAI 兼容服务，落库的下发方式是标准字段：
	// 模型名保持原样，档位通过 reasoning_effort 传递，不猜 CPA 的括号后缀。
	if _, err := client.Complete(context.Background(), Config{
		BaseURL:           server.URL,
		Model:             "proxy-thinking-model",
		Timeout:           time.Second,
		ReasoningEffort:   "high",
		ReasoningDelivery: ReasoningDeliveryChatField,
	}, []Message{{Role: "user", Content: "hi"}}, nil); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if got := (*captured)["model"]; got != "proxy-thinking-model" {
		t.Fatalf("request model = %v, want proxy-thinking-model（不得靠同名/能力声明猜后缀）", got)
	}
	if got := (*captured)["reasoning_effort"]; got != "high" {
		t.Fatalf("reasoning_effort = %v, want high", got)
	}

	// 同一个模型 ID 在普通服务上必须走标准字段：模型名不带后缀，档位只在字段里。
	// 这是审查阻塞项的直接回归用例——同名不代表就是 CPA。
	if _, err := client.Complete(context.Background(), Config{
		BaseURL:           server.URL,
		Model:             "gpt-6.3-astra",
		Timeout:           time.Second,
		ReasoningEffort:   "high",
		ReasoningDelivery: ReasoningDeliveryChatField,
	}, []Message{{Role: "user", Content: "hi"}}, nil); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if got := (*captured)["model"]; got != "gpt-6.3-astra" {
		t.Fatalf("request model = %v, want gpt-6.3-astra（不得拼 CPA 后缀）", got)
	}
	if got := (*captured)["reasoning_effort"]; got != "high" {
		t.Fatalf("reasoning_effort = %v, want high", got)
	}
}

// TestChatCompletionsReasoningSurvivesCatalogCacheLoss 覆盖审查提出的缓存失效场景：
// /models 目录拿不到（冷启动、缓存过期）时，已保存的下发方式必须继续生效，
// 不能因为查不到档位证据就静默丢弃用户已选的强度。
func TestChatCompletionsReasoningSurvivesCatalogCacheLoss(t *testing.T) {
	// 上游只提供 /chat/completions，/models 直接 404，模拟目录缓存失效。
	baseURL, captured := startCaptureUpstream(t, TransportChatCompletions)
	client := NewWithHTTPClient(http.DefaultClient)

	if _, err := client.Complete(context.Background(), Config{
		BaseURL:           baseURL,
		Model:             "proxy-thinking-model",
		Timeout:           time.Second,
		ReasoningEffort:   "high",
		ReasoningDelivery: ReasoningDeliveryModelSuffix,
	}, []Message{{Role: "user", Content: "hi"}}, nil); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if got := (*captured)["model"]; got != "proxy-thinking-model(high)" {
		t.Fatalf("request model = %v, want proxy-thinking-model(high)", got)
	}

	// 手写过后缀的老配置即使提供方在 /models 里声明了档位，也继续按后缀下发，
	// 不被改成标准字段形式：用户实测过的写法优先。
	if got := ResolveReasoningDelivery(TransportChatCompletions, true, []string{"low", "high"}); got != ReasoningDeliveryModelSuffix {
		t.Fatalf("legacy suffix delivery = %q, want %q", got, ReasoningDeliveryModelSuffix)
	}
	// 没有确认过 CPA 后缀、也没声明档位时，不能凭空拼后缀：请求保持原样。
	if got := ResolveReasoningDelivery(TransportChatCompletions, false, nil); got != "" {
		t.Fatalf("plain service delivery = %q, want empty", got)
	}
	// 声明了档位但没确认 CPA 后缀时，只走标准字段。
	if got := ResolveReasoningDelivery(TransportChatCompletions, false, []string{"low", "high"}); got != ReasoningDeliveryChatField {
		t.Fatalf("declared levels delivery = %q, want %q", got, ReasoningDeliveryChatField)
	}
	// 内置表退休后，手写后缀的识别只按“括号里是不是标准档位”判断：
	// 标准档位后缀会被拆成基础名 + 档位，非档位的括号内容（例如版本日期）原样保留。
	if base, level, ok := SplitLegacyReasoningSuffix("proxy-thinking-model(high)"); !ok ||
		base != "proxy-thinking-model" || level != "high" {
		t.Fatalf("标准档位后缀未拆分：base=%q level=%q ok=%v", base, level, ok)
	}
	if _, _, ok := SplitLegacyReasoningSuffix("gpt-5(2024-06)"); ok {
		t.Fatal("非档位的括号内容不应被当成档位后缀")
	}
}

// startCatalogServer 提供一个只返回 /models 的假上游。
func startCatalogServer(t *testing.T, body string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, body)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

// TestStoredReasoningSnapshotDropsRetiredBuiltin 读取落库快照时只放行仍然有效的来源：
// 旧内置表写下的 builtin 快照在升级后立即停用，手填（调用方单独处理）、上游声明与
// 仍兼容 CPA 后缀的探测结果都要保留。
func TestStoredReasoningSnapshotDropsRetiredBuiltin(t *testing.T) {
	tests := []struct {
		name             string
		levels           []string
		source           string
		suffixCompatible bool
		wantLevels       []string
		wantSource       string
	}{
		{
			name: "builtin 快照已退休，不再作为证据", levels: []string{"low", "medium", "high"},
			source: "builtin", suffixCompatible: true, wantLevels: nil, wantSource: "",
		},
		{
			name: "无法识别的来源按未知处理", levels: []string{"high"},
			source: "legacy-table", suffixCompatible: true, wantLevels: nil, wantSource: "",
		},
		{
			name: "上游真实声明保留", levels: []string{"high", "low"},
			source: ReasoningSourceProvider, suffixCompatible: false,
			wantLevels: []string{"low", "high"}, wantSource: ReasoningSourceProvider,
		},
		{
			name: "仍兼容 CPA 后缀的探测结果保留", levels: []string{"low", "medium", "high"},
			source: ReasoningSourceProbe, suffixCompatible: true,
			wantLevels: []string{"low", "medium", "high"}, wantSource: ReasoningSourceProbe,
		},
		{
			name: "后缀授权收回后探测结果失效", levels: []string{"low", "medium", "high"},
			source: ReasoningSourceProbe, suffixCompatible: false, wantLevels: nil, wantSource: "",
		},
		{
			name: "没有档位就没有来源", levels: nil,
			source: ReasoningSourceProvider, suffixCompatible: true, wantLevels: nil, wantSource: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			levels, source := StoredReasoningSnapshot(tt.levels, tt.source, tt.suffixCompatible)
			if !reflect.DeepEqual(levels, tt.wantLevels) || source != tt.wantSource {
				t.Fatalf("StoredReasoningSnapshot(%v, %q, %v) = (%v, %q), want (%v, %q)",
					tt.levels, tt.source, tt.suffixCompatible, levels, source, tt.wantLevels, tt.wantSource)
			}
		})
	}
}
