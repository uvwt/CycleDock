package httpapi

import (
	"net/http"
)

type notificationPreferencesResponse struct {
	TodoCompletionNotificationsEnabled bool `json:"todo_completion_notifications_enabled"`
}

func (api *API) getNotificationPreferences(w http.ResponseWriter, r *http.Request) {
	identity := identityFromRequest(r)
	preferences, err := api.store.GetNotificationPreferences(r.Context(), identity.WorkspaceID)
	if err != nil {
		api.handleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, notificationPreferencesResponse{
		TodoCompletionNotificationsEnabled: preferences.TodoCompletionNotificationsEnabled,
	})
}

func (api *API) setNotificationPreferences(w http.ResponseWriter, r *http.Request) {
	var request struct {
		TodoCompletionNotificationsEnabled *bool `json:"todo_completion_notifications_enabled"`
	}
	if !decodeJSON(w, r, &request) {
		return
	}
	if request.TodoCompletionNotificationsEnabled == nil {
		writeError(w, http.StatusBadRequest, "invalid_notification_preferences", "todo_completion_notifications_enabled is required")
		return
	}
	identity := identityFromRequest(r)
	preferences, err := api.store.SetTodoCompletionNotificationsEnabled(
		r.Context(), identity.WorkspaceID, *request.TodoCompletionNotificationsEnabled,
	)
	if err != nil {
		api.handleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, notificationPreferencesResponse{
		TodoCompletionNotificationsEnabled: preferences.TodoCompletionNotificationsEnabled,
	})
}
