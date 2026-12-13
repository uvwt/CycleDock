package httpapi

// 该文件集中处理模型路由的思考强度：能力查询、保存校验与回显都走同一套 modelclient 规则。
// 只读上游 /models 的短时缓存，不额外联网、不依赖管理密钥，也不硬编码任何用户域名。

import (
	"github.com/uvwt/CycleDock/internal/store"
)

// routeDeclaredReasoningLevels 读取上游在 /models 里声明的思考档位。
// baseURL 为空时退回到 API 凭据上的地址（OpenAI 兼容路由允许只配凭据）。
// 缓存未命中返回 nil，调用方应退回 modelclient 的内置受控表；两者都没有时
// 表示该模型没有可得证据，界面隐藏档位控件、保留手填模型名。
func (api *API) routeDeclaredReasoningLevels(baseURL, credentialBaseURL, modelID string) []string {
	if api == nil || api.model == nil || modelID == "" {
		return nil
	}
	normalized := store.NormalizeAPIBaseURL(baseURL)
	if normalized == "" {
		normalized = store.NormalizeAPIBaseURL(credentialBaseURL)
	}
	if normalized == "" {
		return nil
	}
	levels, ok := api.model.CachedProviderReasoningLevels(normalized, modelID)
	if !ok {
		return nil
	}
	return levels
}
