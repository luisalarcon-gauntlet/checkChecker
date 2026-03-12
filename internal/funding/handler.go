package funding

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/yourusername/mobile-check-deposit/internal/store"
)

// HandlerStore extends FundingStore with read operations the handler needs.
type HandlerStore interface {
	FundingStore
	GetLedgerEntriesForTransfer(ctx context.Context, transferID string) ([]*store.LedgerEntry, error)
	ListOperatorActions(ctx context.Context, transferID string) ([]*store.OperatorAction, error)
}

// TransferDetail is the full response for a single deposit lookup.
type TransferDetail struct {
	Transfer        *store.Transfer          `json:"transfer"`
	LedgerEntries   []*store.LedgerEntry     `json:"ledger_entries"`
	OperatorActions []*store.OperatorAction  `json:"operator_actions"`
}

// Handler serves deposit HTTP endpoints.
type Handler struct {
	svc   *FundingService
	store HandlerStore
}

// NewHandler creates a Handler backed by the given service and store.
func NewHandler(svc *FundingService, s HandlerStore) *Handler {
	return &Handler{svc: svc, store: s}
}

// HandleCreateDeposit handles POST /api/deposits
// Accepts multipart/form-data: account_id, correspondent_id, amount (cents as string),
// front_image, back_image, notes.
func (h *Handler) HandleCreateDeposit(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_form", "Could not parse multipart form")
		return
	}

	accountID := r.FormValue("account_id")
	correspondentID := r.FormValue("correspondent_id")
	amountStr := r.FormValue("amount")
	notes := r.FormValue("notes")

	if accountID == "" || correspondentID == "" || amountStr == "" {
		writeJSONError(w, http.StatusUnprocessableEntity, "invalid_request", "account_id, correspondent_id, and amount are required")
		return
	}

	amount, err := strconv.ParseInt(amountStr, 10, 64)
	if err != nil || amount <= 0 {
		writeJSONError(w, http.StatusUnprocessableEntity, "invalid_amount", "amount must be a positive integer (cents)")
		return
	}

	req := DepositRequest{
		AccountID:       accountID,
		CorrespondentID: correspondentID,
		Amount:          amount,
		FrontImage:      readFormFile(r, "front_image"),
		BackImage:       readFormFile(r, "back_image"),
		Notes:           notes,
	}

	slog.Info("deposit submitted",
		"account_id", accountID,
		"correspondent_id", correspondentID,
		"amount_cents", amount,
	)

	transfer, err := h.svc.ProcessDeposit(r.Context(), req)
	if err != nil {
		switch {
		case errors.Is(err, ErrUnknownCorrespondent):
			writeJSONError(w, http.StatusUnprocessableEntity, "unknown_correspondent", "Correspondent ID not recognized")
		case errors.Is(err, ErrInvalidRequest):
			writeJSONError(w, http.StatusUnprocessableEntity, "invalid_request", "Invalid deposit request")
		default:
			slog.Error("deposit processing failed", "error", err)
			writeJSONError(w, http.StatusInternalServerError, "internal_error", "Deposit processing failed")
		}
		return
	}

	// Rejected transfers return 200 (not an error, just a business outcome)
	if transfer.Status == store.StatusRejected {
		writeJSON(w, http.StatusOK, transfer)
		return
	}

	writeJSON(w, http.StatusCreated, transfer)
}

// HandleGetDeposit handles GET /api/deposits/{id}
func (h *Handler) HandleGetDeposit(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeJSONError(w, http.StatusBadRequest, "missing_id", "Transfer ID is required")
		return
	}

	detail, err := h.buildTransferDetail(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrTransferNotFound) {
			writeJSONError(w, http.StatusNotFound, "not_found", "Transfer not found")
			return
		}
		slog.Error("get deposit failed", "transfer_id", id, "error", err)
		writeJSONError(w, http.StatusInternalServerError, "internal_error", "Failed to retrieve transfer")
		return
	}

	writeJSON(w, http.StatusOK, detail)
}

// HandleListDeposits handles GET /api/deposits
func (h *Handler) HandleListDeposits(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	filters := store.TransferFilters{
		Status:    store.TransferStatus(q.Get("status")),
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
	if v := q.Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			filters.Limit = n
		}
	}
	if v := q.Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			filters.Offset = n
		}
	}

	transfers, err := h.store.ListTransfers(r.Context(), filters)
	if err != nil {
		slog.Error("list deposits failed", "error", err)
		writeJSONError(w, http.StatusInternalServerError, "internal_error", "Failed to list transfers")
		return
	}

	if transfers == nil {
		transfers = []*store.Transfer{}
	}
	writeJSON(w, http.StatusOK, transfers)
}

// HandlePostFunds handles POST /api/deposits/{id}/post-funds
func (h *Handler) HandlePostFunds(w http.ResponseWriter, r *http.Request) {
	id := pathSegment(r, -2) // /api/deposits/{id}/post-funds → id is second-to-last
	if id == "" {
		id = r.PathValue("id")
	}
	if id == "" {
		writeJSONError(w, http.StatusBadRequest, "missing_id", "Transfer ID is required")
		return
	}

	// Verify transfer is in Approved status before attempting to post
	transfer, err := h.store.GetTransfer(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrTransferNotFound) {
			writeJSONError(w, http.StatusNotFound, "not_found", "Transfer not found")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "internal_error", "Failed to retrieve transfer")
		return
	}
	if transfer.Status != store.StatusApproved {
		writeJSONError(w, http.StatusUnprocessableEntity, "invalid_status",
			"Transfer must be in Approved status to post funds (current: "+string(transfer.Status)+")")
		return
	}

	if err := h.svc.PostFunds(r.Context(), id); err != nil {
		slog.Error("post funds failed", "transfer_id", id, "error", err)
		writeJSONError(w, http.StatusInternalServerError, "internal_error", "Failed to post funds")
		return
	}

	updated, err := h.store.GetTransfer(r.Context(), id)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal_error", "Funds posted but failed to retrieve updated transfer")
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

// HandleSimulateReturn is intentionally left unimplemented here.
// The route POST /api/deposits/{id}/simulate-return is registered
// directly to reversal.Handler.HandleSimulateReturn in cmd/server/main.go.

// buildTransferDetail assembles the full transfer detail response.
func (h *Handler) buildTransferDetail(ctx context.Context, transferID string) (*TransferDetail, error) {
	transfer, err := h.store.GetTransfer(ctx, transferID)
	if err != nil {
		return nil, err
	}
	ledger, _ := h.store.GetLedgerEntriesForTransfer(ctx, transferID)
	actions, _ := h.store.ListOperatorActions(ctx, transferID)

	if ledger == nil {
		ledger = []*store.LedgerEntry{}
	}
	if actions == nil {
		actions = []*store.OperatorAction{}
	}

	return &TransferDetail{
		Transfer:        transfer,
		LedgerEntries:   ledger,
		OperatorActions: actions,
	}, nil
}

// pathSegment extracts a path segment by index (negative = from end).
func pathSegment(r *http.Request, idx int) string {
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if idx < 0 {
		idx = len(parts) + idx
	}
	if idx < 0 || idx >= len(parts) {
		return ""
	}
	return parts[idx]
}

func readFormFile(r *http.Request, field string) []byte {
	f, _, err := r.FormFile(field)
	if err != nil {
		return nil
	}
	defer f.Close()
	buf := make([]byte, 0, 1024)
	tmp := make([]byte, 512)
	for {
		n, err := f.Read(tmp)
		buf = append(buf, tmp[:n]...)
		if err != nil {
			break
		}
	}
	return buf
}

func writeJSON(w http.ResponseWriter, code int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, code int, errKey, message string) {
	writeJSON(w, code, map[string]string{
		"error":   errKey,
		"message": message,
	})
}
