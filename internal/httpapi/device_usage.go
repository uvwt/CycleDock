package httpapi

import (
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/uvwt/CycleDock/internal/store"
)

func (api *API) listCardDeviceUsage(w http.ResponseWriter, r *http.Request) {
	cardID, ok := parseUUIDParam(w, r, "cardID")
	if !ok {
		return
	}
	query := r.URL.Query()
	var scheduleID uuid.NullUUID
	if raw := query.Get("schedule_id"); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil || id == uuid.Nil {
			writeError(w, http.StatusBadRequest, "invalid_id", "invalid schedule_id")
			return
		}
		scheduleID = uuid.NullUUID{UUID: id, Valid: true}
	}
	page, err := api.store.ListCardDeviceUsage(r.Context(), identityFromRequest(r).WorkspaceID, cardID, scheduleID, query.Get("cursor"))
	if errors.Is(err, store.ErrInvalidDeviceUsageCursor) {
		writeError(w, http.StatusBadRequest, "invalid_cursor", "invalid device usage cursor")
		return
	}
	if err != nil {
		api.handleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}
