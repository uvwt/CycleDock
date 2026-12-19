package httpapi

import (
	"errors"
	"net/http"
	"time"

	"github.com/uvwt/CycleDock/internal/domain"
	"github.com/uvwt/CycleDock/internal/overview"
)

// getProjectOverview 返回首页「概要」：程序核实的当前事实 + 最近一次 AI 快照（若可信）。
// 只读当前身份工作区内的项目数据，不改变任何卡片状态、未读或推送。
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
	modelReady := false
	if !api.disableBuiltInAgent {
		settings, settingsErr := api.store.GetAgentSettings(r.Context(), identity.WorkspaceID)
		if settingsErr != nil && !errors.Is(settingsErr, domain.ErrNotFound) {
			api.handleError(w, settingsErr)
			return
		}
		if settingsErr == nil {
			modelReady = overview.ModelReady(settings)
		}
	}
	view := overview.Render(source, snapshot, modelReady, time.Now())
	writeJSON(w, http.StatusOK, view)
}
