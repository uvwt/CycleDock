package httpapi

import (
	"errors"
	"net/http"
	"strings"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/store"
	"github.com/uvwt/CycleDock/internal/websearch"
)

// webSearchSettingsResponse 是工作区联网搜索设置的前端视图：
// 只暴露是否配置了密钥与当前生效的服务商顺序，永不包含密钥明文、密文或尾部字符。
type webSearchSettingsResponse struct {
	WorkspaceID        string          `json:"workspace_id"`
	Enabled            bool            `json:"enabled"`
	ProviderOrder      []string        `json:"provider_order"`
	Configured         map[string]bool `json:"configured"`
	ActiveProviders    []string        `json:"active_providers"`
	SupportedProviders []string        `json:"supported_providers"`
}

type saveWebSearchSettingsRequest struct {
	// WorkspaceID 是前端加载设置时的工作区；与认证上下文不一致说明页面在别的标签页切过工作区，拒绝落库。
	WorkspaceID   string            `json:"workspace_id,omitempty"`
	Enabled       bool              `json:"enabled"`
	ProviderOrder []string          `json:"provider_order"`
	APIKeys       map[string]string `json:"api_keys"`
	ClearAPIKeys  []string          `json:"clear_api_keys"`
}

type testWebSearchRequest struct {
	WorkspaceID string `json:"workspace_id,omitempty"`
	Provider    string `json:"provider"`
	APIKey      string `json:"api_key"`
}

// requireLoadedWorkspace 防止旧标签页把 A 工作区的草稿（含刚输入的新密钥）保存或测试到已切换的 B 工作区。
func requireLoadedWorkspace(w http.ResponseWriter, loaded, current string) bool {
	loaded = strings.TrimSpace(loaded)
	if loaded == "" || loaded == current {
		return true
	}
	writeError(w, http.StatusConflict, "workspace_changed", "workspace changed; reload web search settings before saving")
	return false
}

func webSearchSettingsResponseFrom(workspaceID string, settings store.WebSearchSettings) webSearchSettingsResponse {
	configured := make(map[string]bool, len(store.DefaultWebSearchProviderOrder()))
	for _, provider := range store.DefaultWebSearchProviderOrder() {
		configured[provider] = settings.Configured[provider]
	}
	active := []string{}
	if settings.Enabled {
		for _, provider := range settings.ProviderOrder {
			if configured[provider] {
				active = append(active, provider)
			}
		}
	}
	return webSearchSettingsResponse{
		WorkspaceID:        workspaceID,
		Enabled:            settings.Enabled,
		ProviderOrder:      settings.ProviderOrder,
		Configured:         configured,
		ActiveProviders:    active,
		SupportedProviders: store.DefaultWebSearchProviderOrder(),
	}
}

// getWebSearchSettings 读取当前工作区的联网搜索配置；工作区归属只取认证上下文。
func (api *API) getWebSearchSettings(w http.ResponseWriter, r *http.Request) {
	identity := identityFromRequest(r)
	if !requireWorkspaceOwner(w, identity.Role) {
		return
	}
	settings, err := api.store.GetWebSearchSettings(r.Context(), identity.WorkspaceID)
	if err != nil {
		api.handleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, webSearchSettingsResponseFrom(identity.WorkspaceID.String(), settings))
}

// saveWebSearchSettings 保存启停、服务商顺序，并支持替换/清除密钥。
// 保存成功后立即清理该工作区的冷却状态，后续调用无需重启即可生效。
func (api *API) saveWebSearchSettings(w http.ResponseWriter, r *http.Request) {
	identity := identityFromRequest(r)
	if !requireWorkspaceOwner(w, identity.Role) {
		return
	}
	var request saveWebSearchSettingsRequest
	if !decodeJSON(w, r, &request) {
		return
	}
	if !requireLoadedWorkspace(w, request.WorkspaceID, identity.WorkspaceID.String()) {
		return
	}
	settings, err := api.store.SaveWebSearchSettings(r.Context(), identity.WorkspaceID, store.WebSearchInput{
		Enabled:       request.Enabled,
		ProviderOrder: request.ProviderOrder,
		APIKeys:       request.APIKeys,
		ClearAPIKeys:  request.ClearAPIKeys,
	})
	if err != nil {
		if errors.Is(err, domain.ErrConflict) {
			// store 侧错误只描述服务商名或字段约束，不包含密钥内容。
			writeError(w, http.StatusBadRequest, "invalid_web_search_settings", err.Error())
			return
		}
		api.handleError(w, err)
		return
	}
	if api.webSearch != nil {
		api.webSearch.ResetWorkspace(identity.WorkspaceID)
	}
	writeJSON(w, http.StatusOK, webSearchSettingsResponseFrom(identity.WorkspaceID.String(), settings))
}

// testWebSearchProvider 用请求中的候选密钥或该工作区已保存密钥做一次最小连通性测试。
// 不落库、不改冷却状态、不返回密钥或上游响应正文。
func (api *API) testWebSearchProvider(w http.ResponseWriter, r *http.Request) {
	identity := identityFromRequest(r)
	if !requireWorkspaceOwner(w, identity.Role) {
		return
	}
	var request testWebSearchRequest
	if !decodeJSON(w, r, &request) {
		return
	}
	if !requireLoadedWorkspace(w, request.WorkspaceID, identity.WorkspaceID.String()) {
		return
	}
	provider := strings.ToLower(strings.TrimSpace(request.Provider))
	if !store.IsWebSearchProvider(provider) {
		writeJSON(w, http.StatusOK, websearch.ConnectionTestResult{
			Provider: provider,
			Status:   "invalid_request",
			Message:  "不支持的服务商，仅支持 tavily、exa、firecrawl。",
		})
		return
	}
	apiKey := strings.TrimSpace(request.APIKey)
	if apiKey == "" {
		saved, err := api.store.WebSearchKey(r.Context(), identity.WorkspaceID, provider)
		if errors.Is(err, domain.ErrNotFound) {
			writeJSON(w, http.StatusOK, websearch.ConnectionTestResult{
				Provider: provider,
				Status:   "not_configured",
				Message:  "该服务商尚未保存密钥，请先填写密钥再测试连接。",
			})
			return
		}
		if err != nil {
			api.logger.Error("load web search key for connectivity test failed", "workspace_id", identity.WorkspaceID, "provider", provider)
			writeError(w, http.StatusServiceUnavailable, "web_search_key_unavailable", "已保存的联网搜索密钥无法读取，请重新填写并保存密钥。")
			return
		}
		apiKey = saved
	}
	if api.webSearch == nil {
		writeError(w, http.StatusServiceUnavailable, "web_search_unavailable", "web search service is not configured")
		return
	}
	writeJSON(w, http.StatusOK, api.webSearch.TestProvider(r.Context(), provider, apiKey))
}
