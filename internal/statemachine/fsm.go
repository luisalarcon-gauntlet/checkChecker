package statemachine

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/yourusername/mobile-check-deposit/internal/store"
)

var (
	ErrInvalidTransition = errors.New("statemachine: invalid status transition")
	ErrTransferNotFound  = errors.New("statemachine: transfer not found")
)

// ValidTransitions defines the ONLY allowed state changes.
var ValidTransitions = map[store.TransferStatus][]store.TransferStatus{
	store.StatusRequested:   {store.StatusValidating},
	store.StatusValidating:  {store.StatusAnalyzing, store.StatusRejected},
	store.StatusAnalyzing:   {store.StatusApproved, store.StatusRejected},
	store.StatusApproved:    {store.StatusFundsPosted, store.StatusRejected},
	store.StatusFundsPosted: {store.StatusCompleted, store.StatusReturned},
	store.StatusCompleted:   {}, // terminal
	store.StatusRejected:    {}, // terminal
	store.StatusReturned:    {}, // terminal
}

// FSMStore is the minimal store interface the FSM needs.
type FSMStore interface {
	GetTransfer(ctx context.Context, id string) (*store.Transfer, error)
	UpdateTransferStatus(ctx context.Context, id string, status store.TransferStatus, updatedAt interface{}) error
	CreateAuditLog(ctx context.Context, entry store.AuditLog) error
}

type FSM struct {
	store FSMStore
}

func New(s FSMStore) *FSM {
	return &FSM{store: s}
}

// Transition validates and applies a state change. EVERY status change must go through here.
func (f *FSM) Transition(ctx context.Context, transferID string, toStatus store.TransferStatus, actorID, reason string) error {
	transfer, err := f.store.GetTransfer(ctx, transferID)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrTransferNotFound, transferID)
	}

	if !isValidTransition(transfer.Status, toStatus) {
		return fmt.Errorf("%w: %s → %s", ErrInvalidTransition, transfer.Status, toStatus)
	}

	now := time.Now().UTC()
	if err := f.store.UpdateTransferStatus(ctx, transferID, toStatus, now); err != nil {
		return fmt.Errorf("statemachine: update status: %w", err)
	}

	auditEntry := store.AuditLog{
		ID:         uuid.New().String(),
		EntityType: "transfer",
		EntityID:   transferID,
		Event:      fmt.Sprintf("status_change:%s→%s", transfer.Status, toStatus),
		Detail:     fmt.Sprintf(`{"from":"%s","to":"%s","reason":"%s"}`, transfer.Status, toStatus, reason),
		ActorID:    actorID,
		CreatedAt:  now,
	}
	if err := f.store.CreateAuditLog(ctx, auditEntry); err != nil {
		// Non-blocking: audit write failure should not roll back the state transition.
		_ = err
	}

	return nil
}

func isValidTransition(from, to store.TransferStatus) bool {
	allowed, ok := ValidTransitions[from]
	if !ok {
		return false
	}
	for _, s := range allowed {
		if s == to {
			return true
		}
	}
	return false
}
