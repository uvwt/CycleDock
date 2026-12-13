package httpapi

// 该文件集中处理模型路由的思考强度：能力查询、保存校验与回显都走同一套 modelclient 规则。
// 只读上游 /models 的短时缓存，不额外联网、不依赖管理密钥，也不硬编码任何用户域名。

import (
	"context"
	"fmt"
	"net/http"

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
// 档位优先读保存时落库的快照，缓存为空时才回查目录，避免冷启动把下拉清空。
func (api *API) cardReasoningState(
	ctx context.Context,
	workspaceID uuid.UUID,
	card db.Card,
) ([]string, string) {
	route, ok := api.effectiveCardRoute(ctx, workspaceID, card)
	if !ok {
		return nil, ""
	}
	levels := modelclient.SplitReasoningLevels(route.ReasoningLevels)
	if len(levels) == 0 {
		levels, _ = modelclient.ReasoningLevels(
			api.routeDeclaredReasoningLevels(route.ProviderBaseUrl, "", route.Model),
			route.Model,
		)
	}
	return levels, modelclient.CanonicalReasoningLevel(route.ReasoningEffort)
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
		supported := false
		for _, candidate := range levels {
			if candidate == *level {
				supported = true
				break
			}
		}
		if !supported {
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
		"preferred_reasoning_effort":      updated.PreferredReasoningEffort,
		"reasoning_levels":                levels,
		"route_default_reasoning_effort": routeDefault,
	})
}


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
