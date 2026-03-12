package reversal

import (
	"encoding/json"
	"log/slog"
	"net/http"
)

// Handler serves reversal HTTP endpoints.
type Handler struct {
	svc *ReversalService
}

// NewHandler creates a reversal Handler.
func NewHandler(svc *ReversalService) *Handler {
	return &Handler{svc: svc}
}

// HandleSimulateReturn handles POST /api/deposits/{id}/simulate-return
// Body: { "reason": "NSF - insufficient funds" }
func (h *Handler) HandleSimulateReturn(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeJSON(w, http.StatusBadRequest, errBody("missing_id", "Transfer ID is required"))
		return
	}

	var body struct {
		Reason string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, errBody("invalid_body", "Invalid JSON body"))
		return
	}
	if body.Reason == "" {
		body.Reason = "unspecified return reason"
	}

	result, err := h.svc.ProcessReturn(r.Context(), id, body.Reason)
	if err != nil {
		slog.Error("simulate return failed", "transfer_id", id, "error", err)
		writeJSON(w, http.StatusInternalServerError, errBody("internal_error", "Failed to process return"))
		return
	}

	writeJSON(w, http.StatusOK, result)
}

func writeJSON(w http.ResponseWriter, code int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func errBody(errKey, message string) map[string]string {
	return map[string]string{"error": errKey, "message": message}
}
