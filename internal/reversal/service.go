package reversal

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/yourusername/mobile-check-deposit/internal/statemachine"
	"github.com/yourusername/mobile-check-deposit/internal/store"
)

// ReturnFeeCents is the flat fee charged on every returned check — $30.00.
const ReturnFeeCents = int64(3000)

// ReversalStore is the minimal store interface this service needs.
type ReversalStore interface {
	GetTransfer(ctx context.Context, id string) (*store.Transfer, error)
	UpdateTransfer(ctx context.Context, t *store.Transfer) error
	CreateLedgerEntry(ctx context.Context, e *store.LedgerEntry) error
	GetLedgerEntriesForTransfer(ctx context.Context, transferID string) ([]*store.LedgerEntry, error)
	CreateAuditLog(ctx context.Context, a store.AuditLog) error
}

// ReversalResult contains all details of a processed check return.
type ReversalResult struct {
	TransferID      string    `json:"transfer_id"`
	OriginalAmount  int64     `json:"original_amount"`
	ReversalAmount  int64     `json:"reversal_amount"`
	ReturnFee       int64     `json:"return_fee"`
	NetDebit        int64     `json:"net_debit"`
	ReversalEntryID string    `json:"reversal_entry_id"`
	FeeEntryID      string    `json:"fee_entry_id"`
	Reason          string    `json:"reason"`
	ProcessedAt     time.Time `json:"processed_at"`
}

// ReversalService handles bounced check processing.
type ReversalService struct {
	store ReversalStore
	fsm   *statemachine.FSM
}

// NewReversalService creates a ReversalService.
func NewReversalService(s ReversalStore, fsm *statemachine.FSM) *ReversalService {
	return &ReversalService{store: s, fsm: fsm}
}

// ProcessReturn handles a bounced check: creates reversal + fee ledger entries,
// updates transfer notes and return fee, then transitions to Returned.
func (s *ReversalService) ProcessReturn(ctx context.Context, transferID string, reason string) (*ReversalResult, error) {
	transfer, err := s.store.GetTransfer(ctx, transferID)
	if err != nil {
		return nil, fmt.Errorf("reversal: get transfer: %w", err)
	}

	now := time.Now().UTC()

	// 1. Create REVERSAL ledger entry — funds go back to omnibus, debiting the investor
	reversalID := uuid.New().String()
	reversalEntry := &store.LedgerEntry{
		ID:            reversalID,
		TransferID:    transfer.ID,
		ToAccountID:   transfer.OmnibusAccountID,
		FromAccountID: transfer.AccountID,
		Type:          "MOVEMENT",
		Memo:          "FREE",
		SubType:       "REVERSAL",
		TransferType:  "CHECK",
		Currency:      "USD",
		Amount:        transfer.Amount,
		PostedAt:      now,
		IsReversal:    true,
	}
	if err := s.store.CreateLedgerEntry(ctx, reversalEntry); err != nil {
		return nil, fmt.Errorf("reversal: create reversal entry: %w", err)
	}

	// 2. Create RETURN_FEE ledger entry — flat $30 fee debited from investor
	feeID := uuid.New().String()
	feeEntry := &store.LedgerEntry{
		ID:            feeID,
		TransferID:    transfer.ID,
		ToAccountID:   "FEE-ACCOUNT",
		FromAccountID: transfer.AccountID,
		Type:          "MOVEMENT",
		Memo:          "FREE",
		SubType:       "RETURN_FEE",
		TransferType:  "CHECK",
		Currency:      "USD",
		Amount:        ReturnFeeCents,
		PostedAt:      now,
		IsReversal:    false,
	}
	if err := s.store.CreateLedgerEntry(ctx, feeEntry); err != nil {
		return nil, fmt.Errorf("reversal: create fee entry: %w", err)
	}

	// 3. Update transfer record with return fee and reason note
	transfer.ReturnFee = ReturnFeeCents
	transfer.Notes = fmt.Sprintf("Returned: %s", reason)
	transfer.UpdatedAt = now
	if err := s.store.UpdateTransfer(ctx, transfer); err != nil {
		return nil, fmt.Errorf("reversal: update transfer: %w", err)
	}

	// 4. Transition: FundsPosted → Returned
	if err := s.fsm.Transition(ctx, transferID, store.StatusReturned, "system", reason); err != nil {
		return nil, fmt.Errorf("reversal: fsm transition: %w", err)
	}

	// 5. Append audit log
	_ = s.store.CreateAuditLog(ctx, store.AuditLog{
		ID:         uuid.New().String(),
		EntityType: "transfer",
		EntityID:   transferID,
		Event:      "check_returned",
		Detail:     fmt.Sprintf(`{"reason":%q,"reversal_entry":%q,"fee_entry":%q,"return_fee":%d}`, reason, reversalID, feeID, ReturnFeeCents),
		ActorID:    "system",
		CreatedAt:  now,
	})

	// 6. Stub notification — no real email in MVP
	slog.Info("investor notification stub: check returned",
		"transfer_id", transferID,
		"account_id", transfer.AccountID,
		"return_fee_cents", ReturnFeeCents,
		"reason", reason,
	)

	return &ReversalResult{
		TransferID:      transferID,
		OriginalAmount:  transfer.Amount,
		ReversalAmount:  transfer.Amount,
		ReturnFee:       ReturnFeeCents,
		NetDebit:        transfer.Amount + ReturnFeeCents,
		ReversalEntryID: reversalID,
		FeeEntryID:      feeID,
		Reason:          reason,
		ProcessedAt:     now,
	}, nil
}
