package store

import (
	"fmt"
	"time"
)

// TransferStatus represents the current lifecycle state of a deposit.
type TransferStatus string

const (
	StatusRequested   TransferStatus = "Requested"
	StatusValidating  TransferStatus = "Validating"
	StatusAnalyzing   TransferStatus = "Analyzing"
	StatusApproved    TransferStatus = "Approved"
	StatusFundsPosted TransferStatus = "FundsPosted"
	StatusCompleted   TransferStatus = "Completed"
	StatusRejected    TransferStatus = "Rejected"
	StatusReturned    TransferStatus = "Returned"
)

// FormatDollars converts int64 cents to a display string. Never use float64 for money.
func FormatDollars(cents int64) string {
	return fmt.Sprintf("$%d.%02d", cents/100, cents%100)
}

type Transfer struct {
	ID                string         `json:"id" db:"id"`
	AccountID         string         `json:"account_id" db:"account_id"`
	CorrespondentID   string         `json:"correspondent_id" db:"correspondent_id"`
	OmnibusAccountID  string         `json:"omnibus_account_id" db:"omnibus_account_id"`
	Amount            int64          `json:"amount" db:"amount"`                   // cents
	Status            TransferStatus `json:"status" db:"status"`
	VendorTransactionID string       `json:"vendor_transaction_id" db:"vendor_transaction_id"`
	MICRData          string         `json:"micr_data" db:"micr_data"`             // JSON blob
	VendorScore       float64        `json:"vendor_score" db:"vendor_score"`
	RiskIndicators    string         `json:"risk_indicators" db:"risk_indicators"` // JSON array string
	EnteredAmount     int64          `json:"entered_amount" db:"entered_amount"`
	RecognizedAmount  int64          `json:"recognized_amount" db:"recognized_amount"`
	FrontImagePath    string         `json:"front_image_path" db:"front_image_path"`
	BackImagePath     string         `json:"back_image_path" db:"back_image_path"`
	SubmittedAt       time.Time      `json:"submitted_at" db:"submitted_at"`
	ProcessingDate    time.Time      `json:"processing_date" db:"processing_date"`
	UpdatedAt         time.Time      `json:"updated_at" db:"updated_at"`
	SettlementBatchID string         `json:"settlement_batch_id" db:"settlement_batch_id"`
	ReturnFee         int64          `json:"return_fee" db:"return_fee"`
	Notes             string         `json:"notes" db:"notes"`
	RequiresReview    bool           `json:"requires_review" db:"requires_review"`
}

type LedgerEntry struct {
	ID            string    `json:"id" db:"id"`
	TransferID    string    `json:"transfer_id" db:"transfer_id"`
	ToAccountID   string    `json:"to_account_id" db:"to_account_id"`
	FromAccountID string    `json:"from_account_id" db:"from_account_id"`
	Type          string    `json:"type" db:"type"`          // always "MOVEMENT"
	Memo          string    `json:"memo" db:"memo"`          // always "FREE"
	SubType       string    `json:"sub_type" db:"sub_type"`  // DEPOSIT | REVERSAL | RETURN_FEE
	TransferType  string    `json:"transfer_type" db:"transfer_type"` // always "CHECK"
	Currency      string    `json:"currency" db:"currency"`  // always "USD"
	Amount        int64     `json:"amount" db:"amount"`      // cents
	PostedAt      time.Time `json:"posted_at" db:"posted_at"`
	IsReversal    bool      `json:"is_reversal" db:"is_reversal"`
}

type OperatorAction struct {
	ID             string         `json:"id" db:"id"`
	TransferID     string         `json:"transfer_id" db:"transfer_id"`
	OperatorID     string         `json:"operator_id" db:"operator_id"`
	Action         string         `json:"action" db:"action"` // APPROVE | REJECT | OVERRIDE_CONTRIBUTION
	Reason         string         `json:"reason" db:"reason"`
	PreviousStatus TransferStatus `json:"previous_status" db:"previous_status"`
	NewStatus      TransferStatus `json:"new_status" db:"new_status"`
	CreatedAt      time.Time      `json:"created_at" db:"created_at"`
}

type SettlementBatch struct {
	ID             string     `json:"id" db:"id"`
	ProcessingDate string     `json:"processing_date" db:"processing_date"` // YYYY-MM-DD
	GeneratedAt    time.Time  `json:"generated_at" db:"generated_at"`
	TransferCount  int        `json:"transfer_count" db:"transfer_count"`
	TotalAmount    int64      `json:"total_amount" db:"total_amount"` // cents
	FilePath       string     `json:"file_path" db:"file_path"`
	AcknowledgedAt *time.Time `json:"acknowledged_at" db:"acknowledged_at"`
	Status         string     `json:"status" db:"status"` // PENDING | SUBMITTED | ACKNOWLEDGED
}

type AuditLog struct {
	ID         string    `json:"id" db:"id"`
	EntityType string    `json:"entity_type" db:"entity_type"` // transfer | ledger | settlement
	EntityID   string    `json:"entity_id" db:"entity_id"`
	Event      string    `json:"event" db:"event"`
	Detail     string    `json:"detail" db:"detail"` // JSON blob
	ActorID    string    `json:"actor_id" db:"actor_id"`
	CreatedAt  time.Time `json:"created_at" db:"created_at"`
}

// TransferFilters for list queries.
type TransferFilters struct {
	Status    TransferStatus
	AccountID string
	DateFrom  time.Time
	DateTo    time.Time
	MinAmount int64
	MaxAmount int64
	Limit     int
	Offset    int
}
