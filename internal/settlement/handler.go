package settlement

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"

	"github.com/yourusername/mobile-check-deposit/internal/store"
)

// Handler serves settlement HTTP endpoints.
type Handler struct {
	svc *SettlementService
}

// NewHandler creates a settlement Handler.
func NewHandler(svc *SettlementService) *Handler {
	return &Handler{svc: svc}
}

// HandleGenerateBatch handles POST /api/settlement/generate
func (h *Handler) HandleGenerateBatch(w http.ResponseWriter, r *http.Request) {
	batch, err := h.svc.GenerateBatch(r.Context())
	if err != nil {
		if errors.Is(err, ErrNoBatchableDeposits) {
			writeJSON(w, http.StatusConflict, errBody("no_batchable_deposits", "No FundsPosted deposits available for batching"))
			return
		}
		slog.Error("generate batch failed", "error", err)
		writeJSON(w, http.StatusInternalServerError, errBody("internal_error", "Failed to generate settlement batch"))
		return
	}

	writeJSON(w, http.StatusCreated, map[string]interface{}{
		"id":              batch.ID,
		"transfer_count":  batch.TransferCount,
		"total_amount":    batch.TotalAmount,
		"file_path":       batch.FilePath,
		"processing_date": batch.ProcessingDate,
		"status":          batch.Status,
	})
}

// HandleListBatches handles GET /api/settlement/batches
func (h *Handler) HandleListBatches(w http.ResponseWriter, r *http.Request) {
	batches, err := h.svc.ListBatches(r.Context())
	if err != nil {
		slog.Error("list batches failed", "error", err)
		writeJSON(w, http.StatusInternalServerError, errBody("internal_error", "Failed to list settlement batches"))
		return
	}
	if batches == nil {
		batches = []*store.SettlementBatch{}
	}
	writeJSON(w, http.StatusOK, batches)
}

// HandleGetBatch handles GET /api/settlement/batches/{id}
func (h *Handler) HandleGetBatch(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeJSON(w, http.StatusBadRequest, errBody("missing_id", "Batch ID is required"))
		return
	}

	batch, err := h.svc.GetBatch(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, errBody("not_found", "Settlement batch not found"))
		return
	}

	transfers, err := h.svc.GetBatchTransfers(r.Context(), id)
	if err != nil {
		slog.Error("get batch transfers failed", "batch_id", id, "error", err)
		transfers = []*store.Transfer{}
	}
	if transfers == nil {
		transfers = []*store.Transfer{}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"batch":     batch,
		"transfers": transfers,
	})
}

// HandleGetBatchFile handles GET /api/settlement/batches/{id}/file
func (h *Handler) HandleGetBatchFile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeJSON(w, http.StatusBadRequest, errBody("missing_id", "Batch ID is required"))
		return
	}

	batch, err := h.svc.GetBatch(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, errBody("not_found", "Settlement batch not found"))
		return
	}

	fileBytes, err := os.ReadFile(batch.FilePath)
	if err != nil {
		slog.Error("read batch file failed", "batch_id", id, "file_path", batch.FilePath, "error", err)
		writeJSON(w, http.StatusInternalServerError, errBody("file_not_found", "Settlement file could not be read"))
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(fileBytes)
}

// HandleAcknowledgeBatch handles POST /api/settlement/batches/{id}/acknowledge
func (h *Handler) HandleAcknowledgeBatch(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeJSON(w, http.StatusBadRequest, errBody("missing_id", "Batch ID is required"))
		return
	}

	if err := h.svc.AcknowledgeBatch(r.Context(), id); err != nil {
		slog.Error("acknowledge batch failed", "batch_id", id, "error", err)
		writeJSON(w, http.StatusInternalServerError, errBody("internal_error", "Failed to acknowledge batch"))
		return
	}

	batch, err := h.svc.GetBatch(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, errBody("internal_error", "Batch acknowledged but failed to retrieve updated record"))
		return
	}
	writeJSON(w, http.StatusOK, batch)
}

func writeJSON(w http.ResponseWriter, code int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func errBody(errKey, message string) map[string]string {
	return map[string]string{"error": errKey, "message": message}
}
