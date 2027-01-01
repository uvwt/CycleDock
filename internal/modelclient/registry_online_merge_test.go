package modelclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// newModelsDevServer 起一个返回固定 models.dev payload 的本地源，让测试走真实 HTTP 解析链路。
func newModelsDevServer(t *testing.T, payload string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(payload))
	}))
	t.Cleanup(server.Close)
	return server
}

// modelsDevPayload 按 models.dev 的分渠道结构拼装 payload：provider -> model -> 容量三元组。
func modelsDevPayload(t *testing.T, providers map[string]map[string]registryEntry) string {
	t.Helper()
	providerPayloads := make(map[string]any, len(providers))
	for providerKey, models := range providers {
		modelPayloads := make(map[string]any, len(models))
		for modelID, entry := range models {
			modelPayloads[modelID] = map[string]any{
				"id": modelID,
				"limit": map[string]int{
					"context": entry.contextWindow,
					"input":   entry.maxInput,
					"output":  entry.maxOutput,
				},
			}
		}
		providerPayloads[providerKey] = map[string]any{"models": modelPayloads}
	}
	raw, err := json.Marshal(providerPayloads)
	if err != nil {
		t.Fatalf("序列化 models.dev payload 失败: %v", err)
	}
	return string(raw)
}

// TestModelsDevBareNameMergeIsDeterministic 复现线上 models.dev 形态：同一裸名被多个渠道同时声明，
// 第三方渠道只给 32K 限流窗口、官方规格是 1M。旧实现按 map 遍历顺序「谁先写入谁占位」，
// 同一份 payload 反复同步会得到不同容量。
func TestModelsDevBareNameMergeIsDeterministic(t *testing.T) {
	capacityMillion := registryEntry{contextWindow: 1048576, maxInput: 1048576, maxOutput: 393216}
	capacityThirdPartySmall := registryEntry{contextWindow: 32768, maxInput: 32768, maxOutput: 32768}
	thirdPartyProviders := []string{"qvac", "together", "fireworks", "novita", "hyperbolic", "siliconflow", "cometapi"}
	thirdPartySpec := func() map[string]registryEntry {
		return map[string]registryEntry{"deepseek-v4.1-flash": capacityMillion}
	}

	// 线上真实形态：deepseek / alibaba 这类官方条目里没有 deepseek-v4.1-flash，
	// 裸名只由第三方渠道声明，容量从 32K 到 1M 各不相同。
	thirdPartyOnly := make(map[string]map[string]registryEntry, len(thirdPartyProviders))
	thirdPartyOnly["qvac"] = map[string]registryEntry{"deepseek-v4.1-flash": capacityThirdPartySmall}
	for _, providerKey := range thirdPartyProviders[1:] {
		thirdPartyOnly[providerKey] = thirdPartySpec()
	}

	tests := []struct {
		name      string
		providers map[string]map[string]registryEntry
	}{
		{
			name: "官方条目与第三方限流窗口冲突时取官方",
			providers: map[string]map[string]registryEntry{
				"deepseek": {"deepseek-v4.1-flash": capacityMillion},
				"qvac":     {"deepseek-v4.1-flash": capacityThirdPartySmall},
			},
		},
		{
			name:      "无官方条目时取第三方渠道共识值",
			providers: thirdPartyOnly,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := newModelsDevServer(t, modelsDevPayload(t, tt.providers))
			client := &http.Client{}

			// 每轮都重新解析同一份 payload，Go map 迭代顺序在轮次之间不同，足以暴露随机覆盖。
			const runs = 30
			var first registryEntry
			for i := 0; i < runs; i++ {
				entries := make(map[string]registryEntry, 64)
				if err := fetchModelsDevCatalog(context.Background(), client, server.URL, entries); err != nil {
					t.Fatalf("第 %d 轮解析 models.dev 失败: %v", i+1, err)
				}
				bare := entries["deepseek-v4.1-flash"]
				if bare != capacityMillion {
					t.Fatalf("第 %d 轮裸名容量应为 1M，得到 %+v", i+1, bare)
				}
				if i == 0 {
					first = bare
					continue
				}
				if bare != first {
					t.Fatalf("裸名容量在多次解析间漂移：首轮 %+v，第 %d 轮 %+v", first, i+1, bare)
				}
			}

			// 渠道限定键保留各自真实声明：第三方 32K 不会被抹掉，但也不会冒充模型规格。
			finalEntries := make(map[string]registryEntry, 64)
			if err := fetchModelsDevCatalog(context.Background(), client, server.URL, finalEntries); err != nil {
				t.Fatalf("解析 models.dev 失败: %v", err)
			}
			if got := finalEntries["qvac/deepseek-v4.1-flash"]; got != capacityThirdPartySmall {
				t.Fatalf("渠道限定键 qvac/deepseek-v4.1-flash 应保留 32K，得到 %+v", got)
			}
		})
	}
}

// TestChooseModelsDevBareEntry 用受控声明顺序覆盖裁定规则本身，
// 确保结果只取决于渠道可信层级与票数，与声明先后无关。
func TestChooseModelsDevBareEntry(t *testing.T) {
	million := registryEntry{contextWindow: 1048576, maxInput: 1048576, maxOutput: 393216}
	small := registryEntry{contextWindow: 32768, maxInput: 32768, maxOutput: 32768}
	mid := registryEntry{contextWindow: 262144, maxInput: 262144, maxOutput: 65536}

	tests := []struct {
		name         string
		declarations []modelsDevDeclaration
		want         registryEntry
		wantOK       bool
	}{
		{
			name: "官方条目优先于第三方，即使第三方排在前面",
			declarations: []modelsDevDeclaration{
				{providerKey: "qvac", entry: small},
				{providerKey: "deepseek", entry: million},
			},
			want:   million,
			wantOK: true,
		},
		{
			name: "官方同族别名 alibaba-cn 按官方层级处理",
			declarations: []modelsDevDeclaration{
				{providerKey: "qvac", entry: small},
				{providerKey: "alibaba-cn", entry: million},
			},
			want:   million,
			wantOK: true,
		},
		{
			name: "官方条目排在后面同样胜出",
			declarations: []modelsDevDeclaration{
				{providerKey: "deepseek", entry: million},
				{providerKey: "qvac", entry: small},
			},
			want:   million,
			wantOK: true,
		},
		{
			name: "无官方条目时取第三方共识值",
			declarations: []modelsDevDeclaration{
				{providerKey: "qvac", entry: small},
				{providerKey: "together", entry: mid},
				{providerKey: "fireworks", entry: mid},
			},
			want:   mid,
			wantOK: true,
		},
		{
			name: "单渠道声明直接取该渠道的确定值",
			declarations: []modelsDevDeclaration{
				{providerKey: "qvac", entry: small},
			},
			want:   small,
			wantOK: true,
		},
		{
			name: "第三方之间无共识时标记未知而不是挑一个",
			declarations: []modelsDevDeclaration{
				{providerKey: "qvac", entry: small},
				{providerKey: "together", entry: million},
			},
			wantOK: false,
		},
		{
			name: "官方条目之间互相矛盾时同样标记未知",
			declarations: []modelsDevDeclaration{
				{providerKey: "deepseek", entry: million},
				{providerKey: "alibaba-cn", entry: mid},
			},
			wantOK: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := chooseModelsDevBareEntry(tt.declarations)
			if ok != tt.wantOK {
				t.Fatalf("判定结果 ok=%v，期望 %v（得到 %+v）", ok, tt.wantOK, got)
			}
			if ok && got != tt.want {
				t.Fatalf("裁定容量 %+v，期望 %+v", got, tt.want)
			}
		})
	}
}

// TestOnlineRegistryDoesNotOverrideCurated 验证线上场景：models.dev 里 deepseek-v4.1-flash
// 只有第三方 32K 声明，内置表精确收录的 1M 必须继续生效，排队中的长尾模型仍由在线目录补位。
func TestOnlineRegistryDoesNotOverrideCurated(t *testing.T) {
	server := newModelsDevServer(t, modelsDevPayload(t, map[string]map[string]registryEntry{
		"qvac": {"deepseek-v4.1-flash": {contextWindow: 32768, maxInput: 32768, maxOutput: 32768}},
		"together": {
			"mistral-next-2026": {contextWindow: 524288, maxInput: 524288, maxOutput: 65536},
		},
	}))

	restore := SetOnlineRegistryURLsForTest(server.URL, "")
	defer restore()

	if err := SyncOnlineModelRegistryFromURLs(context.Background(), &http.Client{}, server.URL, ""); err != nil {
		t.Fatalf("同步在线目录失败: %v", err)
	}

	limits, canonical, ok := LookupRegistryModelLimitsWithCanonical("deepseek-v4.1-flash", "")
	if !ok || canonical != "deepseek-v4.1-flash" {
		t.Fatalf("期望命中内置 deepseek-v4.1-flash，得到 ok=%v canonical=%q limits=%+v", ok, canonical, limits)
	}
	if limits.ContextWindowTokens != 1048576 || limits.MaxInputTokens != 1048576 || limits.MaxOutputTokens != 393216 || limits.Source != LimitsSourceRegistry {
		t.Fatalf("内置 1M 容量被在线目录顶掉，得到 %+v", limits)
	}

	// 渠道限定键仍然保留第三方自己的 32K，说明信息没有被丢弃，只是不再冒充模型规格。
	thirdParty, _, ok := LookupRegistryModelLimitsWithCanonical("qvac/deepseek-v4.1-flash", "")
	if !ok || thirdParty.ContextWindowTokens != 32768 {
		t.Fatalf("期望 qvac/deepseek-v4.1-flash 保留 32K，得到 ok=%v limits=%+v", ok, thirdParty)
	}

	// 内置表未收录的长尾模型依旧由在线目录提供容量。
	longTail, _, ok := LookupRegistryModelLimitsWithCanonical("mistral-next-2026", "")
	if !ok || longTail.ContextWindowTokens != 524288 || longTail.MaxOutputTokens != 65536 {
		t.Fatalf("期望在线目录补位 mistral-next-2026，得到 ok=%v limits=%+v", ok, longTail)
	}
}
