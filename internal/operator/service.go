package operator

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/yourusername/mobile-check-deposit/internal/statemachine"
	"github.com/yourusername/mobile-check-deposit/internal/store"
)

var (
	ErrReasonRequired   = errors.New("operator: rejection reason is required")
	ErrOperatorRequired = errors.New("operator: operator ID is required")
)

// OperatorStore is the minimal store interface this service needs.
type OperatorStore interface {
	GetTransfer(ctx context.Context, id string) (*store.Transfer, error)
	ListTransfers(ctx context.Context, f store.TransferFilters) ([]*store.Transfer, error)
	CreateOperatorAction(ctx context.Context, a *store.OperatorAction) error
	ListOperatorActions(ctx context.Context, transferID string) ([]*store.OperatorAction, error)
	GetLedgerEntriesForTransfer(ctx context.Context, transferID string) ([]*store.LedgerEntry, error)
	CreateAuditLog(ctx context.Context, a store.AuditLog) error
	ListAuditLogs(ctx context.Context, entityType, entityID string) ([]*store.AuditLog, error)
}

// FundsPoster is how operator triggers ledger posting after approve.
type FundsPoster interface {
	PostFunds(ctx context.Context, transferID string) error
}

// TransferDetail is the full view of a transfer with all related records.
type TransferDetail struct {
	Transfer        *store.Transfer          `json:"transfer"`
	LedgerEntries   []*store.LedgerEntry     `json:"ledger_entries"`
	OperatorActions []*store.OperatorAction  `json:"operator_actions"`
	AuditLog        []*store.AuditLog        `json:"audit_log"`
}

// ReviewFilters narrows the operator review queue.
type ReviewFilters struct {
	DateFrom  time.Time
	DateTo    time.Time
	AccountID string
	MinAmount int64
	MaxAmount int64
}

// ApproveRequest is the input to ApproveTransfer.
type ApproveRequest struct {
	TransferID string
	OperatorID string
	Notes      string
}

// RejectRequest is the input to RejectTransfer.
type RejectRequest struct {
	TransferID string
	OperatorID string
	Reason     string
}

// OperatorService manages the manual review workflow for flagged deposits.
type OperatorService struct {
	store   OperatorStore
	fsm     *statemachine.FSM
	funding FundsPoster
}

// NewOperatorService creates an OperatorService.
func NewOperatorService(s OperatorStore, fsm *statemachine.FSM, f FundsPoster) *OperatorService {
	return &OperatorService{store: s, fsm: fsm, funding: f}
}

// GetReviewQueue returns all transfers in Analyzing status that require operator review.
func (s *OperatorService) GetReviewQueue(ctx context.Context, filters ReviewFilters) ([]*TransferDetail, error) {
	transfers, err := s.store.ListTransfers(ctx, store.TransferFilters{
		Status:    store.StatusAnalyzing,
		AccountID: filters.AccountID,
		DateFrom:  filters.DateFrom,
		DateTo:    filters.DateTo,
		MinAmount: filters.MinAmount,
		MaxAmount: filters.MaxAmount,
	})
	if err != nil {
		return nil, err
	}

	var details []*TransferDetail
	for _, tr := range transfers {
		if !tr.RequiresReview {
			continue
		}
		detail, err := s.GetTransferDetail(ctx, tr.ID)
		if err != nil {
			continue
		}
		details = append(details, detail)
	}
	return details, nil
}

// GetTransferDetail assembles the full transfer view with all related records.
func (s *OperatorService) GetTransferDetail(ctx context.Context, transferID string) (*TransferDetail, error) {
	transfer, err := s.store.GetTransfer(ctx, transferID)
	if err != nil {
		return nil, err
	}

	ledger, _ := s.store.GetLedgerEntriesForTransfer(ctx, transferID)
	actions, _ := s.store.ListOperatorActions(ctx, transferID)
	auditLogs, _ := s.store.ListAuditLogs(ctx, "transfer", transferID)

	if ledger == nil {
		ledger = []*store.LedgerEntry{}
	}
	if actions == nil {
		actions = []*store.OperatorAction{}
	}
	if auditLogs == nil {
		auditLogs = []*store.AuditLog{}
	}

	return &TransferDetail{
		Transfer:        transfer,
		LedgerEntries:   ledger,
		OperatorActions: actions,
		AuditLog:        auditLogs,
	}, nil
}

// ApproveTransfer approves a flagged deposit: Analyzing → Approved → FundsPosted, logs action.
func (s *OperatorService) ApproveTransfer(ctx context.Context, req ApproveRequest) error {
	if req.OperatorID == "" {
		return ErrOperatorRequired
	}

	transfer, err := s.store.GetTransfer(ctx, req.TransferID)
	if err != nil {
		return err
	}
	prevStatus := transfer.Status

	// Analyzing → Approved
	if err := s.fsm.Transition(ctx, req.TransferID, store.StatusApproved, req.OperatorID, "operator approved"); err != nil {
		return err
	}

	// Approved → FundsPosted (creates ledger entry)
	if err := s.funding.PostFunds(ctx, req.TransferID); err != nil {
		return fmt.Errorf("operator: post funds after approve: %w", err)
	}

	action := &store.OperatorAction{
		ID:             uuid.New().String(),
		TransferID:     req.TransferID,
		OperatorID:     req.OperatorID,
		Action:         "APPROVE",
		Reason:         req.Notes,
		PreviousStatus: prevStatus,
		NewStatus:      store.StatusFundsPosted,
		CreatedAt:      time.Now().UTC(),
	}
	return s.store.CreateOperatorAction(ctx, action)
}

// RejectTransfer rejects a flagged deposit with a mandatory reason, logs action.
func (s *OperatorService) RejectTransfer(ctx context.Context, req RejectRequest) error {
	if req.Reason == "" {
		return ErrReasonRequired
	}
	if req.OperatorID == "" {
		return ErrOperatorRequired
	}

	transfer, err := s.store.GetTransfer(ctx, req.TransferID)
	if err != nil {
		return err
	}
	prevStatus := transfer.Status

	if err := s.fsm.Transition(ctx, req.TransferID, store.StatusRejected, req.OperatorID, req.Reason); err != nil {
		return err
	}

	action := &store.OperatorAction{
		ID:             uuid.New().String(),
		TransferID:     req.TransferID,
		OperatorID:     req.OperatorID,
		Action:         "REJECT",
		Reason:         req.Reason,
		PreviousStatus: prevStatus,
		NewStatus:      store.StatusRejected,
		CreatedAt:      time.Now().UTC(),
	}
	return s.store.CreateOperatorAction(ctx, action)
}
