package operator

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/yourusername/mobile-check-deposit/internal/store"
)

// AuditLogStore adds paginated audit log access for the handler.
type AuditLogStore interface {
	ListAuditLogs(ctx context.Context, entityType, entityID string) ([]*store.AuditLog, error)
}

// Handler serves operator review HTTP endpoints.
type Handler struct {
	svc      *OperatorService
	auditLog AuditLogStore
}

// NewHandler creates a Handler.
func NewHandler(svc *OperatorService, auditLog AuditLogStore) *Handler {
	return &Handler{svc: svc, auditLog: auditLog}
}

// HandleGetQueue handles GET /api/operator/queue
func (h *Handler) HandleGetQueue(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	filters := ReviewFilters{
		AccountID: q.Get("account_id"),
	}
	if v := q.Get("date_from"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			filters.DateFrom = t
		}
	}
	if v := q.Get("date_to"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			filters.DateTo = t
		}
	}
	if v := q.Get("amount_min"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			filters.MinAmount = n
		}
	}
	if v := q.Get("amount_max"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			filters.MaxAmount = n
		}
	}

	queue, err := h.svc.GetReviewQueue(r.Context(), filters)
	if err != nil {
		slog.Error("get review queue failed", "error", err)
		writeJSON(w, http.StatusInternalServerError, errBody("internal_error", "Failed to retrieve review queue"))
		return
	}
	if queue == nil {
		queue = []*TransferDetail{}
	}
	writeJSON(w, http.StatusOK, queue)
}

// HandleGetTransfer handles GET /api/operator/transfers/{id}
func (h *Handler) HandleGetTransfer(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeJSON(w, http.StatusBadRequest, errBody("missing_id", "Transfer ID is required"))
		return
	}

	detail, err := h.svc.GetTransferDetail(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrTransferNotFound) {
			writeJSON(w, http.StatusNotFound, errBody("not_found", "Transfer not found"))
			return
		}
		slog.Error("get transfer detail failed", "transfer_id", id, "error", err)
		writeJSON(w, http.StatusInternalServerError, errBody("internal_error", "Failed to retrieve transfer"))
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

// HandleApproveTransfer handles POST /api/operator/transfers/{id}/approve
func (h *Handler) HandleApproveTransfer(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeJSON(w, http.StatusBadRequest, errBody("missing_id", "Transfer ID is required"))
		return
	}

	var body struct {
		OperatorID string `json:"operator_id"`
		Notes      string `json:"notes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, errBody("invalid_body", "Invalid JSON body"))
		return
	}

	req := ApproveRequest{
		TransferID: id,
		OperatorID: body.OperatorID,
		Notes:      body.Notes,
	}

	if err := h.svc.ApproveTransfer(r.Context(), req); err != nil {
		switch {
		case errors.Is(err, ErrOperatorRequired):
			writeJSON(w, http.StatusUnprocessableEntity, errBody("operator_required", err.Error()))
		default:
			slog.Error("approve transfer failed", "transfer_id", id, "error", err)
			writeJSON(w, http.StatusInternalServerError, errBody("internal_error", "Failed to approve transfer"))
		}
		return
	}

	detail, err := h.svc.GetTransferDetail(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, errBody("internal_error", "Transfer approved but failed to retrieve updated detail"))
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

// HandleRejectTransfer handles POST /api/operator/transfers/{id}/reject
func (h *Handler) HandleRejectTransfer(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeJSON(w, http.StatusBadRequest, errBody("missing_id", "Transfer ID is required"))
		return
	}

	var body struct {
		OperatorID string `json:"operator_id"`
		Reason     string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, errBody("invalid_body", "Invalid JSON body"))
		return
	}

	req := RejectRequest{
		TransferID: id,
		OperatorID: body.OperatorID,
		Reason:     body.Reason,
	}

	if err := h.svc.RejectTransfer(r.Context(), req); err != nil {
		switch {
		case errors.Is(err, ErrReasonRequired):
			writeJSON(w, http.StatusUnprocessableEntity, errBody("reason_required", err.Error()))
		case errors.Is(err, ErrOperatorRequired):
			writeJSON(w, http.StatusUnprocessableEntity, errBody("operator_required", err.Error()))
		default:
			slog.Error("reject transfer failed", "transfer_id", id, "error", err)
			writeJSON(w, http.StatusInternalServerError, errBody("internal_error", "Failed to reject transfer"))
		}
		return
	}

	detail, err := h.svc.GetTransferDetail(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, errBody("internal_error", "Transfer rejected but failed to retrieve updated detail"))
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

// HandleGetAuditLogForTransfer handles GET /api/operator/audit-log/{id}
func (h *Handler) HandleGetAuditLogForTransfer(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeJSON(w, http.StatusBadRequest, errBody("missing_id", "Transfer ID is required"))
		return
	}

	logs, err := h.auditLog.ListAuditLogs(r.Context(), "transfer", id)
	if err != nil {
		slog.Error("get audit log failed", "transfer_id", id, "error", err)
		writeJSON(w, http.StatusInternalServerError, errBody("internal_error", "Failed to retrieve audit log"))
		return
	}
	if logs == nil {
		logs = []*store.AuditLog{}
	}
	writeJSON(w, http.StatusOK, logs)
}

// HandleListAuditLog handles GET /api/operator/audit-log (paginated)
func (h *Handler) HandleListAuditLog(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	entityType := q.Get("entity_type")
	entityID := q.Get("entity_id")

	if entityType == "" {
		entityType = "transfer"
	}

	logs, err := h.auditLog.ListAuditLogs(r.Context(), entityType, entityID)
	if err != nil {
		slog.Error("list audit log failed", "error", err)
		writeJSON(w, http.StatusInternalServerError, errBody("internal_error", "Failed to retrieve audit log"))
		return
	}
	if logs == nil {
		logs = []*store.AuditLog{}
	}
	writeJSON(w, http.StatusOK, logs)
}

func writeJSON(w http.ResponseWriter, code int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func errBody(errKey, message string) map[string]string {
	return map[string]string{"error": errKey, "message": message}
}
