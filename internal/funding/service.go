package funding

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/yourusername/mobile-check-deposit/internal/statemachine"
	"github.com/yourusername/mobile-check-deposit/internal/store"
	"github.com/yourusername/mobile-check-deposit/internal/vendor"
)

var (
	ErrUnknownCorrespondent = errors.New("funding: unknown correspondent ID")
	ErrDepositLimitExceeded = errors.New("funding: deposit amount exceeds limit")
	ErrInvalidRequest       = errors.New("funding: invalid deposit request")
)

// CorrespondentEntry holds per-correspondent config loaded from config/correspondents.json.
type CorrespondentEntry struct {
	OmnibusAccountID  string `json:"omnibusAccountID"`
	DepositLimitCents int64  `json:"depositLimitCents"`
	Name              string `json:"name"`
}

// CorrespondentConfig maps correspondentID → config.
type CorrespondentConfig map[string]CorrespondentEntry

// VendorClient is the interface funding uses to call the vendor stub.
type VendorClient interface {
	Validate(ctx context.Context, req vendor.VendorRequest) (*vendor.VendorResponse, error)
}

// FundingStore is the minimal store interface funding needs.
type FundingStore interface {
	CreateTransfer(ctx context.Context, t *store.Transfer) error
	GetTransfer(ctx context.Context, id string) (*store.Transfer, error)
	UpdateTransfer(ctx context.Context, t *store.Transfer) error
	UpdateTransferStatus(ctx context.Context, id string, s store.TransferStatus, updatedAt interface{}) error
	ListTransfers(ctx context.Context, f store.TransferFilters) ([]*store.Transfer, error)
	CreateLedgerEntry(ctx context.Context, e *store.LedgerEntry) error
}

// DepositRequest is the input to ProcessDeposit.
type DepositRequest struct {
	AccountID       string
	CorrespondentID string
	Amount          int64 // cents
	FrontImage      []byte
	BackImage       []byte
	Notes           string
}

// FundingService is the core business logic for check deposit processing.
type FundingService struct {
	store     FundingStore
	vendor    VendorClient
	fsm       *statemachine.FSM
	config    CorrespondentConfig
	eodHour   int
	eodMinute int
}

// NewFundingService creates a FundingService. EOD cutoff values are read from env vars.
func NewFundingService(s FundingStore, v VendorClient, fsm *statemachine.FSM, cfg CorrespondentConfig) *FundingService {
	eodHour, _ := strconv.Atoi(os.Getenv("EOD_CUTOFF_HOUR"))
	eodMinute, _ := strconv.Atoi(os.Getenv("EOD_CUTOFF_MINUTE"))
	if eodHour == 0 {
		eodHour = 18
	}
	if eodMinute == 0 {
		eodMinute = 30
	}
	return &FundingService{
		store:     s,
		vendor:    v,
		fsm:       fsm,
		config:    cfg,
		eodHour:   eodHour,
		eodMinute: eodMinute,
	}
}

// LoadCorrespondentConfig reads and parses a correspondents JSON config file.
func LoadCorrespondentConfig(path string) (CorrespondentConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("funding: read correspondent config: %w", err)
	}
	var cfg CorrespondentConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("funding: parse correspondent config: %w", err)
	}
	return cfg, nil
}

// ProcessDeposit runs the full deposit pipeline:
// validate input → create record → vendor call → business rules → set final status.
func (s *FundingService) ProcessDeposit(ctx context.Context, req DepositRequest) (*store.Transfer, error) {
	if req.AccountID == "" || req.CorrespondentID == "" || req.Amount <= 0 {
		return nil, ErrInvalidRequest
	}

	corrConfig, ok := s.config[req.CorrespondentID]
	if !ok {
		return nil, ErrUnknownCorrespondent
	}

	now := time.Now().UTC()
	transfer := &store.Transfer{
		ID:               uuid.New().String(),
		AccountID:        req.AccountID,
		CorrespondentID:  req.CorrespondentID,
		OmnibusAccountID: corrConfig.OmnibusAccountID,
		Amount:           req.Amount,
		EnteredAmount:    req.Amount,
		Status:           store.StatusRequested,
		SubmittedAt:      now,
		ProcessingDate:   s.resolveProcessingDate(),
		UpdatedAt:        now,
		Notes:            req.Notes,
	}
	if err := s.store.CreateTransfer(ctx, transfer); err != nil {
		return nil, fmt.Errorf("funding: create transfer: %w", err)
	}

	// Requested → Validating
	if err := s.fsm.Transition(ctx, transfer.ID, store.StatusValidating, "system", "starting vendor validation"); err != nil {
		return nil, err
	}
	transfer.Status = store.StatusValidating

	// Call vendor stub for image quality, MICR, amount verification
	vendorResp, err := s.vendor.Validate(ctx, vendor.VendorRequest{
		AccountID:  req.AccountID,
		Amount:     req.Amount,
		FrontImage: req.FrontImage,
		BackImage:  req.BackImage,
	})
	if err != nil {
		return nil, fmt.Errorf("funding: vendor validation: %w", err)
	}

	// Persist vendor-returned data to the transfer record
	micrBytes, _ := json.Marshal(vendorResp.MICRData)
	transfer.VendorTransactionID = vendorResp.TransactionID
	transfer.VendorScore = vendorResp.RiskScore
	transfer.RecognizedAmount = vendorResp.OCRAmount
	transfer.RiskIndicators = marshalStringSlice(vendorResp.RiskIndicators)
	transfer.MICRData = string(micrBytes)
	transfer.RequiresReview = vendorResp.RequiresReview
	transfer.UpdatedAt = time.Now().UTC()
	_ = s.store.UpdateTransfer(ctx, transfer)

	// Vendor hard rejection: IQA failure, duplicate detection
	if vendorResp.Rejected {
		_ = s.fsm.Transition(ctx, transfer.ID, store.StatusRejected, "vendor", vendorResp.RejectionReason)
		transfer.Status = store.StatusRejected
		return transfer, nil
	}

	// Validating → Analyzing (apply business rules)
	_ = s.fsm.Transition(ctx, transfer.ID, store.StatusAnalyzing, "system", "applying business rules")
	transfer.Status = store.StatusAnalyzing

	if rejected, reason := s.applyBusinessRules(ctx, transfer, corrConfig); rejected {
		transfer.Notes = reason
		transfer.UpdatedAt = time.Now().UTC()
		_ = s.store.UpdateTransfer(ctx, transfer)
		_ = s.fsm.Transition(ctx, transfer.ID, store.StatusRejected, "system", reason)
		transfer.Status = store.StatusRejected
		return transfer, nil
	}

	// Review required → stay in Analyzing for operator queue
	if vendorResp.RequiresReview {
		return transfer, nil
	}

	// All checks passed → Approved
	_ = s.fsm.Transition(ctx, transfer.ID, store.StatusApproved, "system", "all checks passed")
	transfer.Status = store.StatusApproved
	return transfer, nil
}

// applyBusinessRules checks deposit limit and internal duplicate detection.
// Returns (rejected bool, reason string).
func (s *FundingService) applyBusinessRules(ctx context.Context, transfer *store.Transfer, cfg CorrespondentEntry) (bool, string) {
	limit := cfg.DepositLimitCents
	if limit == 0 {
		limit = 500000 // default $5,000
	}
	if transfer.Amount > limit {
		return true, fmt.Sprintf("deposit_limit_exceeded: amount %d > limit %d", transfer.Amount, limit)
	}

	// Internal duplicate detection: same account + amount + MICR in last 30 days
	thirtyDaysAgo := time.Now().UTC().AddDate(0, 0, -30)
	existing, _ := s.store.ListTransfers(ctx, store.TransferFilters{
		AccountID: transfer.AccountID,
		DateFrom:  thirtyDaysAgo,
		MinAmount: transfer.Amount,
		MaxAmount: transfer.Amount,
	})
	for _, ex := range existing {
		if ex.ID != transfer.ID &&
			ex.MICRData == transfer.MICRData &&
			ex.MICRData != "" && // only flag if MICR data is present
			ex.Status != store.StatusRejected &&
			ex.Status != store.StatusReturned {
			return true, "internal_duplicate_detected"
		}
	}

	return false, ""
}

// PostFunds creates the ledger entry and transitions the transfer to FundsPosted.
func (s *FundingService) PostFunds(ctx context.Context, transferID string) error {
	transfer, err := s.store.GetTransfer(ctx, transferID)
	if err != nil {
		return err
	}

	entry := &store.LedgerEntry{
		ID:            uuid.New().String(),
		TransferID:    transfer.ID,
		ToAccountID:   transfer.AccountID,
		FromAccountID: transfer.OmnibusAccountID,
		Type:          "MOVEMENT",
		Memo:          "FREE",
		SubType:       "DEPOSIT",
		TransferType:  "CHECK",
		Currency:      "USD",
		Amount:        transfer.Amount,
		PostedAt:      time.Now().UTC(),
		IsReversal:    false,
	}
	if err := s.store.CreateLedgerEntry(ctx, entry); err != nil {
		return fmt.Errorf("funding: create ledger entry: %w", err)
	}

	return s.fsm.Transition(ctx, transferID, store.StatusFundsPosted, "system", "ledger entry posted")
}

// resolveProcessingDate returns today or the next business day if after the EOD cutoff.
func (s *FundingService) resolveProcessingDate() time.Time {
	central, err := time.LoadLocation("America/Chicago")
	if err != nil {
		return time.Now().UTC()
	}
	nowCT := time.Now().In(central)
	cutoff := time.Date(nowCT.Year(), nowCT.Month(), nowCT.Day(), s.eodHour, s.eodMinute, 0, 0, central)
	if nowCT.After(cutoff) {
		next := nowCT.AddDate(0, 0, 1)
		for next.Weekday() == time.Saturday || next.Weekday() == time.Sunday {
			next = next.AddDate(0, 0, 1)
		}
		return next.UTC()
	}
	return nowCT.UTC()
}

func marshalStringSlice(ss []string) string {
	b, _ := json.Marshal(ss)
	return string(b)
}
