package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"

	"github.com/uvwt/CycleDock/internal/auth"
	"github.com/uvwt/CycleDock/internal/domain"
)

type apiError struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	decoder := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		slog.Warn("decode JSON request failed", "error", err, "path", r.URL.Path)
		writeError(w, http.StatusBadRequest, "invalid_json", "invalid JSON request")
		return false
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid_json", "request must contain one JSON object")
		return false
	}
	return true
}

// decodeOptionalJSON 解析可选的 JSON 请求体；允许空请求体（向后兼容无参数 POST 请求）。
func decodeOptionalJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if r.Body == nil {
		return true
	}
	decoder := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return true
		}
		slog.Warn("decode JSON request failed", "error", err, "path", r.URL.Path)
		writeError(w, http.StatusBadRequest, "invalid_json", "invalid JSON request")
		return false
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid_json", "request must contain one JSON object")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if value != nil {
		_ = json.NewEncoder(w).Encode(value)
	}
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	var response apiError
	response.Error.Code = code
	response.Error.Message = message
	writeJSON(w, status, response)
}

func (api *API) handleError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, auth.ErrUnauthorized):
		writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
	case errors.Is(err, auth.ErrLoginDisabled):
		writeError(w, http.StatusServiceUnavailable, "login_disabled", "self-hosted login is not configured")
	case errors.Is(err, auth.ErrMultipleWorkspaces):
		writeError(w, http.StatusConflict, "workspace_conflict", "self-hosted login requires a single workspace")
	case errors.Is(err, auth.ErrWorkspaceAccess):
		writeError(w, http.StatusForbidden, "workspace_access_denied", "workspace membership is required")
	case errors.Is(err, domain.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "resource not found")
	case errors.Is(err, domain.ErrValidation):
		writeError(w, http.StatusBadRequest, "validation_error", err.Error())
	case errors.Is(err, domain.ErrIdempotencyMismatch):
		writeError(w, http.StatusConflict, "idempotency_mismatch", "idempotency key was reused with different content")
	case errors.Is(err, domain.ErrBuiltInAgentDisabled):
		writeError(w, http.StatusConflict, "builtin_agent_disabled", err.Error())
	case errors.Is(err, domain.ErrConflict), errors.Is(err, domain.ErrRunNotCurrent), errors.Is(err, domain.ErrAttemptNotCurrent):
		writeError(w, http.StatusConflict, "conflict", err.Error())
	case errors.Is(err, domain.ErrHumanRequired):
		writeError(w, http.StatusForbidden, "human_required", "this action requires a human")
	case errors.Is(err, domain.ErrCheckinDisabled):
		writeError(w, http.StatusConflict, "checkin_disabled", err.Error())
	case errors.Is(err, domain.ErrInvalidTransition):
		writeError(w, http.StatusConflict, "invalid_transition", err.Error())
	default:
		api.logger.Error("http api error", slog.Any("error", err))
		writeError(w, http.StatusInternalServerError, "internal_error", "internal server error")
	}
}

func requireJSONWrites(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch:
			if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
				writeError(w, http.StatusForbidden, "cross_site_request", "cross-site write requests are not allowed")
				return
			}
			mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if isAttachmentUploadRoute(r) {
				if err != nil || !strings.EqualFold(mediaType, "multipart/form-data") {
					writeError(w, http.StatusUnsupportedMediaType, "multipart_required", "Content-Type must be multipart/form-data")
					return
				}
				break
			}
			if err != nil || !strings.EqualFold(mediaType, "application/json") {
				writeError(w, http.StatusUnsupportedMediaType, "json_required", "Content-Type must be application/json")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
