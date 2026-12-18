package httpapi

// 该文件集中处理模型路由的思考强度：能力查询、保存校验与回显都走同一套 modelclient 规则。
// 读路径只用上游 /models 的短时缓存；只有保存路由时才在缓存未命中时补一次短超时探测。
// 不硬编码任何用户域名，也不把“同名模型”当成某种服务商的证据。

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/modelclient"
	"github.com/uvwt/CycleDock/internal/realtime"
	"github.com/uvwt/CycleDock/internal/store"
	"github.com/uvwt/CycleDock/internal/store/db"
)

// effectiveCardRoute 返回卡片真正发请求时会优先命中的模型路由。
// 顺序与 Runner 的 prioritizeRoutes 保持一致：卡片优先路由 → 卡片类型默认 → 工作区默认 → 第一条启用路由。
func (api *API) effectiveCardRoute(
	ctx context.Context,
	workspaceID uuid.UUID,
	card db.Card,
) (store.ModelRoute, bool) {
	settings, err := api.store.GetAgentSettings(ctx, workspaceID)
	if err != nil {
		return store.ModelRoute{}, false
	}
	var kindDefault uuid.NullUUID
	switch card.Kind {
	case string(domain.CardKindDiscussion):
		kindDefault = settings.DiscussionModelRouteID
	case string(domain.CardKindOngoing):
		kindDefault = settings.PlanModelRouteID
	}
	for _, candidate := range []uuid.NullUUID{card.PreferredModelRouteID, kindDefault, settings.DefaultModelRouteID} {
		if !candidate.Valid || candidate.UUID == uuid.Nil {
			continue
		}
		for i := range settings.Routes {
			if settings.Routes[i].ID == candidate.UUID && settings.Routes[i].Enabled {
				return settings.Routes[i], true
			}
		}
	}
	for i := range settings.Routes {
		if settings.Routes[i].Enabled {
			return settings.Routes[i], true
		}
	}
	return store.ModelRoute{}, false
}

// cardReasoningState 返回该卡当前生效模型路由支持的档位与路由默认强度。
// 档位顺序：路由上手填的档位优先，其次保存时落库的自动快照，最后才回查目录缓存；
// 三者都没有时返回空，调用方按“未知”处理，不猜也不套任何模型名白名单。
// 落库快照统一按来源过滤：旧内置表推断的 builtin 快照在升级后立即停用，
// 聊天里既不展示这些档位，也不会因此放行带着它们的选档与发送。
func (api *API) cardReasoningState(
	ctx context.Context,
	workspaceID uuid.UUID,
	card db.Card,
) ([]string, string) {
	route, ok := api.effectiveCardRoute(ctx, workspaceID, card)
	if !ok {
		return nil, ""
	}
	levels := modelclient.SplitReasoningLevels(route.ReasoningLevelsManual)
	if len(levels) == 0 {
		levels, _ = modelclient.StoredReasoningSnapshot(
			modelclient.SplitReasoningLevels(route.ReasoningLevels),
			route.ReasoningLevelsSource,
			modelclient.RouteReasoningSuffixCompatible(route.Model, route.ReasoningDelivery),
		)
	}
	if len(levels) == 0 {
		levels = api.routeDeclaredReasoningLevels(route.ProviderBaseUrl, "", route.Model)
	}
	return levels, modelclient.CanonicalReasoningLevel(route.ReasoningEffort)
}

// cardSupportsReasoningLevel 判断该卡当前生效模型是否支持某个档位。
// 用在“选完立刻发送”这条路径：发言会带着刚选的档位入队，入队前必须确认它真的可用。
func (api *API) cardSupportsReasoningLevel(
	ctx context.Context,
	workspaceID uuid.UUID,
	cardID uuid.UUID,
	level string,
) bool {
	card, err := api.store.GetCard(ctx, workspaceID, cardID)
	if err != nil {
		return false
	}
	levels, _ := api.cardReasoningState(ctx, workspaceID, card)
	return modelclient.SupportsReasoningLevel(levels, level)
}

// setCardReasoningEffort 设置或清除卡片的会话级思考强度覆盖。
// 空字符串表示清除覆盖、重新跟随路由默认；不写全局路由配置，因此不会串到其他卡片。
func (api *API) setCardReasoningEffort(w http.ResponseWriter, r *http.Request) {
	cardID, ok := parseUUIDParam(w, r, "cardID")
	if !ok {
		return
	}
	var request struct {
		ReasoningEffort *string `json:"reasoning_effort"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	if request.ReasoningEffort == nil {
		writeError(w, http.StatusBadRequest, "invalid_reasoning_effort", "reasoning_effort is required; use an empty string to follow the route default.")
		return
	}
	level, ok := parseOptionalReasoningEffort(w, request.ReasoningEffort)
	if !ok {
		return
	}
	identity := identityFromRequest(r)
	ctx := r.Context()
	card, err := api.store.GetCard(ctx, identity.WorkspaceID, cardID)
	if err != nil {
		api.handleError(w, err)
		return
	}
	levels, routeDefault := api.cardReasoningState(ctx, identity.WorkspaceID, card)
	if level != nil && *level != "" {
		if !modelclient.SupportsReasoningLevel(levels, *level) {
			// 明确拒绝：宁可选不了，也不能存下一个不会生效的档位。
			writeError(w, http.StatusBadRequest, "unsupported_reasoning_effort",
				fmt.Sprintf("Model does not support reasoning effort %q.", *level))
			return
		}
	}
	effort := ""
	if level != nil {
		effort = *level
	}
	updated, err := api.store.SetCardPreferredReasoningEffort(ctx, identity.WorkspaceID, cardID, effort)
	if err != nil {
		api.handleError(w, err)
		return
	}
	if api.live != nil {
		api.live.Publish(cardID, realtime.Event{Type: "card.updated"})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"preferred_reasoning_effort":     updated.PreferredReasoningEffort,
		"reasoning_levels":               levels,
		"route_default_reasoning_effort": routeDefault,
	})
}

// routeDeclaredReasoningLevels 读取上游在 /models 里声明的思考档位。
// baseURL 为空时退回到 API 凭据上的地址（OpenAI 兼容路由允许只配凭据）。
// 缓存未命中返回 nil：没有声明就是没有证据，界面按“未知”显示并保留手填入口，
// 不再按模型名回填任何内置表。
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

// readProviderReasoningLevels 是保存路由与测试连接共用的一次目录读取：缓存未命中时主动探测 /models，
// 让「普通服务声明了档位」这条路径不依赖用户是否先打开过模型列表。
//
// 返回值区分三种情况，调用方据此决定沿用还是作废旧结论：
//   - known=true 且 levels 非空：上游声明了档位，是最可信的能力证据；
//   - known=true 且 levels 为空：目录读到了但确实没有声明，这是“确认不支持”；
//   - known=false：探测失败（无凭据、404、网络问题），能力未知，不能当成不支持。
func (api *API) readProviderReasoningLevels(
	ctx context.Context,
	baseURL, apiKey, modelID string,
) (levels []string, known bool) {
	normalized := store.NormalizeAPIBaseURL(baseURL)
	if normalized == "" || api == nil || api.model == nil {
		return nil, false
	}
	if cached, ok := api.model.CachedProviderReasoningLevels(normalized, modelID); ok {
		return cached, true
	}
	if strings.TrimSpace(modelID) == "" {
		return nil, false
	}
	probeCtx, cancel := context.WithTimeout(ctx, declaredLevelsProbeTimeout)
	defer cancel()
	levels, err := api.model.ProbeProviderReasoningLevels(probeCtx, modelclient.Config{
		BaseURL: normalized,
		APIKey:  strings.TrimSpace(apiKey),
		Timeout: declaredLevelsProbeTimeout,
	}, modelID)
	if err != nil {
		return nil, false
	}
	return levels, true
}

// reasoningTransportForProvider 把服务商类型映射到档位的传输协议。
// OpenAI 兼容服务走 Chat Completions（只有它才需要 CPA 括号后缀这种路由级兼容），
// 其余官方服务走 Responses 的正式 reasoning.effort 字段。
func reasoningTransportForProvider(providerType string) modelclient.Transport {
	if providerType == "" || providerType == "openai_compatible" {
		return modelclient.TransportChatCompletions
	}
	return modelclient.TransportResponses
}

// declaredLevelsProbeTimeout 限制保存配置时为探测档位声明额外付出的等待时间。
const declaredLevelsProbeTimeout = 5 * time.Second

// reasoningSuffixProbeTimeout 限制一次后缀校验探测的等待时间：探测失败只会让档位显示“未知”，
// 不能拖住保存配置这条主流程。
const reasoningSuffixProbeTimeout = 6 * time.Second

// probeReasoningLevelsBySuffix 在路由已确认兼容 CPA 括号后缀、且上游目录没有声明档位时，
// 用非法后缀发一次最小请求，只有上游 4xx 明确列出合法档位时才算识别成功。
//
// 边界：只发往该路由已配置的服务地址，用既有的安全目录客户端（禁重定向、不走代理），
// 请求体固定、不含任何会话内容，也不写凭据日志；失败、超时、成功响应或未知错误都返回 nil，
// 调用方按“能力未知”处理，绝不因此判定为不支持或阻断保存。
func (api *API) probeReasoningLevelsBySuffix(
	ctx context.Context,
	baseURL, apiKey, modelID string,
) []string {
	if api == nil || api.model == nil || strings.TrimSpace(modelID) == "" {
		return nil
	}
	normalized := store.NormalizeAPIBaseURL(baseURL)
	if normalized == "" {
		return nil
	}
	probeCtx, cancel := context.WithTimeout(ctx, reasoningSuffixProbeTimeout)
	defer cancel()
	levels, err := api.model.ProbeReasoningLevelsBySuffix(probeCtx, modelclient.Config{
		BaseURL: normalized,
		APIKey:  apiKey,
		Timeout: reasoningSuffixProbeTimeout,
	}, modelID)
	if err != nil {
		return nil
	}
	return levels
}

// routeReasoningPrior 读取已保存路由的档位结论，供测试连接等“尚未保存”的路径判断能否沿用。
// 能力快照与下发方式一起带出来，保证沿用时两者成对，不会只剩一半。
// 读不到路由（新路由或已删除）时返回零值，调用方按“没有历史证据”处理。
func (api *API) routeReasoningPrior(
	ctx context.Context,
	workspaceID uuid.UUID,
	routeID string,
) modelclient.RouteReasoningPrior {
	parsed, err := uuid.Parse(strings.TrimSpace(routeID))
	if err != nil {
		return modelclient.RouteReasoningPrior{}
	}
	settings, err := api.store.GetAgentSettings(ctx, workspaceID)
	if err != nil {
		return modelclient.RouteReasoningPrior{}
	}
	for _, route := range settings.Routes {
		if route.ID == parsed {
			return modelclient.RouteReasoningPrior{
				Model:     route.Model,
				BaseURL:   route.ProviderBaseUrl,
				Transport: reasoningTransportForProvider(route.ProviderType),
				Delivery:  route.ReasoningDelivery,
				Levels:    modelclient.SplitReasoningLevels(route.ReasoningLevels),
				Source:    route.ReasoningLevelsSource,
				Manual:    modelclient.SplitReasoningLevels(route.ReasoningLevelsManual),
			}
		}
	}
	return modelclient.RouteReasoningPrior{}
}
