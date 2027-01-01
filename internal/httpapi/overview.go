package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/overview"
)

// OverviewRefresher 是显式手动刷新需要的最小能力：启动一次生成并立刻返回。
// 只有 POST 会用它；GET、打开页面、轮询和浏览器刷新都不经过它，因此绝不会调用模型。
type OverviewRefresher interface {
	RequestManualOverviewRefresh(ctx context.Context, workspaceID, projectID uuid.UUID) (bool, error)
}

// 手动刷新请求的受理结果：started 表示这次真的启动了生成，
// in_flight 表示同一项目已经有生成在途——没有排队，也没有重复生成。
const (
	overviewRefreshStarted  = "started"
	overviewRefreshInFlight = "in_flight"
)

type overviewRefreshResponse struct {
	Status string `json:"status"`
}

// projectOverviewResponse 在概要视图之外，单独给出「手动刷新」的可核实事实。
// View.Refreshing 只表示「按规则应该生成一次」，页面不能用它当在途状态。
type projectOverviewResponse struct {
	overview.View
	Refresh overview.RefreshView `json:"refresh"`
}

// overviewModelReady 判定当前工作区是否有可调用的内置模型路由。
// 内置 Agent 被整体关闭时一律视为不可用，与首页概要的状态判定保持一致。
func (api *API) overviewModelReady(ctx context.Context, workspaceID uuid.UUID) (bool, error) {
	if api.disableBuiltInAgent {
		return false, nil
	}
	settings, err := api.store.GetAgentSettings(ctx, workspaceID)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	return overview.ModelReady(settings), nil
}

// getProjectOverview 返回首页「概要」：程序核实的当前事实 + 最近一次 AI 快照（若可信）。
// 只读当前身份工作区内的项目数据，不改变任何卡片状态、未读或推送，也不会触发任何模型调用。
func (api *API) getProjectOverview(w http.ResponseWriter, r *http.Request) {
	projectID, ok := parseUUIDParam(w, r, "projectID")
	if !ok {
		return
	}
	identity := identityFromRequest(r)
	source, err := api.store.LoadProjectOverviewSource(r.Context(), identity.WorkspaceID, projectID)
	if err != nil {
		api.handleError(w, err)
		return
	}
	snapshot, err := api.store.GetProjectOverviewSnapshot(r.Context(), identity.WorkspaceID, projectID)
	if err != nil {
		api.handleError(w, err)
		return
	}
	modelReady, err := api.overviewModelReady(r.Context(), identity.WorkspaceID)
	if err != nil {
		api.handleError(w, err)
		return
	}
	now := time.Now()
	writeJSON(w, http.StatusOK, projectOverviewResponse{
		View:    overview.Render(source, snapshot, modelReady, now),
		Refresh: overview.BuildRefreshView(snapshot, now),
	})
}

// triggerProjectOverviewRefresh 是工作台「刷新」的显式写入口：立刻为当前项目尝试一次新的 AI 概要生成。
// 它与只读的 GET /overview 严格分开，所以打开页面、轮询、浏览器刷新都不会因此调用模型。
// 同一项目已经有生成在途时不排队、不重复生成，只回 in_flight，由页面按在途事实显示「正在刷新」。
func (api *API) triggerProjectOverviewRefresh(w http.ResponseWriter, r *http.Request) {
	projectID, ok := parseUUIDParam(w, r, "projectID")
	if !ok {
		return
	}
	if api.overviewRefresh == nil {
		writeError(w, http.StatusServiceUnavailable, "overview_refresh_unavailable", "AI overview refresh is not available")
		return
	}
	identity := identityFromRequest(r)
	started, err := api.overviewRefresh.RequestManualOverviewRefresh(r.Context(), identity.WorkspaceID, projectID)
	switch {
	case errors.Is(err, overview.ErrModelUnavailable):
		writeError(w, http.StatusConflict, "overview_no_model", "当前工作区没有可用的模型路由")
		return
	case err != nil:
		api.handleError(w, err)
		return
	}
	status := overviewRefreshInFlight
	if started {
		status = overviewRefreshStarted
	}
	writeJSON(w, http.StatusAccepted, overviewRefreshResponse{Status: status})
}
