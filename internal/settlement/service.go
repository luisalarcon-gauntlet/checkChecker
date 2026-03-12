package settlement

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"github.com/yourusername/mobile-check-deposit/internal/statemachine"
	"github.com/yourusername/mobile-check-deposit/internal/store"
)

var ErrNoBatchableDeposits = errors.New("settlement: no FundsPosted deposits available for batching")

// SettlementStore is the minimal store interface this service needs.
type SettlementStore interface {
	ListUnbatchedApprovedTransfers(ctx context.Context, processingDate string) ([]*store.Transfer, error)
	CreateSettlementBatch(ctx context.Context, b *store.SettlementBatch) error
	GetSettlementBatch(ctx context.Context, id string) (*store.SettlementBatch, error)
	UpdateSettlementBatch(ctx context.Context, b *store.SettlementBatch) error
	ListSettlementBatches(ctx context.Context) ([]*store.SettlementBatch, error)
	AddTransferToBatch(ctx context.Context, transferID, batchID string) error
	GetTransfersByBatchID(ctx context.Context, batchID string) ([]*store.Transfer, error)
	CreateAuditLog(ctx context.Context, a store.AuditLog) error
}

// SettlementService handles EOD batch generation and acknowledgement.
type SettlementService struct {
	store     SettlementStore
	fsm       *statemachine.FSM
	outputDir string
}

// NewSettlementService creates a SettlementService.
func NewSettlementService(s SettlementStore, fsm *statemachine.FSM, outputDir string) *SettlementService {
	return &SettlementService{store: s, fsm: fsm, outputDir: outputDir}
}

// GenerateBatch collects all unbatched FundsPosted transfers, generates the X9 file,
// and transitions them to Completed.
func (s *SettlementService) GenerateBatch(ctx context.Context) (*store.SettlementBatch, error) {
	processingDate := time.Now().UTC().Format("2006-01-02")

	transfers, err := s.store.ListUnbatchedApprovedTransfers(ctx, processingDate)
	if err != nil {
		return nil, fmt.Errorf("settlement: list transfers: %w", err)
	}
	if len(transfers) == 0 {
		return nil, ErrNoBatchableDeposits
	}

	var totalAmount int64
	for _, t := range transfers {
		totalAmount += t.Amount
	}

	batch := &store.SettlementBatch{
		ID:             uuid.New().String(),
		ProcessingDate: processingDate,
		GeneratedAt:    time.Now().UTC(),
		TransferCount:  len(transfers),
		TotalAmount:    totalAmount,
		Status:         "PENDING",
	}

	fileBytes, err := s.generateX9File(batch, transfers)
	if err != nil {
		return nil, fmt.Errorf("settlement: generate file: %w", err)
	}

	if err := os.MkdirAll(s.outputDir, 0755); err != nil {
		return nil, fmt.Errorf("settlement: create output dir: %w", err)
	}
	filePath := filepath.Join(s.outputDir, processingDate+"-"+batch.ID[:8]+".json")
	if err := os.WriteFile(filePath, fileBytes, 0644); err != nil {
		return nil, fmt.Errorf("settlement: write file: %w", err)
	}
	batch.FilePath = filePath
	batch.Status = "SUBMITTED"

	if err := s.store.CreateSettlementBatch(ctx, batch); err != nil {
		return nil, fmt.Errorf("settlement: create batch record: %w", err)
	}

	for _, tr := range transfers {
		if err := s.store.AddTransferToBatch(ctx, tr.ID, batch.ID); err != nil {
			slog.Error("settlement: add transfer to batch", "transfer_id", tr.ID, "error", err)
		}
		if err := s.fsm.Transition(ctx, tr.ID, store.StatusCompleted, "settlement", "included in batch "+batch.ID[:8]); err != nil {
			slog.Error("settlement: transition to Completed", "transfer_id", tr.ID, "error", err)
		}
	}

	_ = s.store.CreateAuditLog(ctx, store.AuditLog{
		ID:         uuid.New().String(),
		EntityType: "settlement",
		EntityID:   batch.ID,
		Event:      "batch_generated",
		Detail:     fmt.Sprintf(`{"transfer_count":%d,"total_amount":%d,"processing_date":"%s"}`, batch.TransferCount, batch.TotalAmount, batch.ProcessingDate),
		ActorID:    "system",
		CreatedAt:  time.Now().UTC(),
	})

	return batch, nil
}

// generateX9File produces an X9-structured JSON settlement file.
func (s *SettlementService) generateX9File(batch *store.SettlementBatch, transfers []*store.Transfer) ([]byte, error) {
	now := time.Now().UTC()
	dateStr := now.Format("20060102")
	timeStr := now.Format("1504")

	type CheckDetail struct {
		RecordType     string `json:"record_type"`
		RoutingNumber  string `json:"routing_number"`
		OnUs           string `json:"on_us"`
		Amount         int64  `json:"amount"`
		SequenceNumber string `json:"sequence_number"`
		ReturnCode     string `json:"return_code"`
	}
	type CheckImages struct {
		FrontImageRef string `json:"front_image_ref"`
		BackImageRef  string `json:"back_image_ref"`
	}
	type Check struct {
		CheckDetail CheckDetail `json:"check_detail"`
		Images      CheckImages `json:"images"`
	}
	type Bundle struct {
		BundleHeader  map[string]interface{} `json:"bundle_header"`
		Checks        []Check                `json:"checks"`
		BundleControl map[string]interface{} `json:"bundle_control"`
	}

	var checks []Check
	for i, tr := range transfers {
		var micrData map[string]interface{}
		_ = json.Unmarshal([]byte(tr.MICRData), &micrData)
		routing := ""
		if micrData != nil {
			if r, ok := micrData["routing_number"].(string); ok {
				routing = r
			}
		}
		checks = append(checks, Check{
			CheckDetail: CheckDetail{
				RecordType:     "25",
				RoutingNumber:  routing,
				OnUs:           tr.AccountID,
				Amount:         tr.Amount,
				SequenceNumber: fmt.Sprintf("%04d", i+1),
				ReturnCode:     "",
			},
			Images: CheckImages{
				FrontImageRef: tr.ID + "_front.jpg",
				BackImageRef:  tr.ID + "_back.jpg",
			},
		})
	}

	x9 := map[string]interface{}{
		"file_header": map[string]interface{}{
			"record_type":           "01",
			"standard_level":        "03",
			"test_file_indicator":   "T",
			"immediate_destination": "000000000",
			"immediate_origin":      "000000000",
			"creation_date":         dateStr,
			"creation_time":         timeStr,
			"resend_indicator":      "N",
			"file_id_modifier":      "A",
		},
		"cash_letter_header": map[string]interface{}{
			"record_type":     "10",
			"collection_type": "01",
			"ecl_date":        dateStr,
		},
		"bundles": []Bundle{
			{
				BundleHeader: map[string]interface{}{
					"record_type": "20",
					"sequence":    1,
				},
				Checks: checks,
				BundleControl: map[string]interface{}{
					"record_type":  "70",
					"item_count":   len(checks),
					"total_amount": batch.TotalAmount,
				},
			},
		},
		"cash_letter_control": map[string]interface{}{
			"record_type":  "90",
			"bundle_count": 1,
			"total_amount": batch.TotalAmount,
		},
		"file_control": map[string]interface{}{
			"record_type":       "99",
			"cash_letter_count": 1,
			"total_amount":      batch.TotalAmount,
			"batch_id":          batch.ID,
			"processing_date":   batch.ProcessingDate,
		},
	}

	return json.MarshalIndent(x9, "", "  ")
}

// AcknowledgeBatch marks a batch as acknowledged by the settlement bank.
func (s *SettlementService) AcknowledgeBatch(ctx context.Context, batchID string) error {
	batch, err := s.store.GetSettlementBatch(ctx, batchID)
	if err != nil {
		return fmt.Errorf("settlement: get batch: %w", err)
	}
	now := time.Now().UTC()
	batch.AcknowledgedAt = &now
	batch.Status = "ACKNOWLEDGED"
	if err := s.store.UpdateSettlementBatch(ctx, batch); err != nil {
		return fmt.Errorf("settlement: acknowledge batch: %w", err)
	}
	return nil
}

// GetBatch retrieves a single settlement batch by ID.
func (s *SettlementService) GetBatch(ctx context.Context, id string) (*store.SettlementBatch, error) {
	return s.store.GetSettlementBatch(ctx, id)
}

// ListBatches returns all settlement batches ordered by generation time descending.
func (s *SettlementService) ListBatches(ctx context.Context) ([]*store.SettlementBatch, error) {
	return s.store.ListSettlementBatches(ctx)
}

// GetBatchTransfers returns the transfers included in a batch.
func (s *SettlementService) GetBatchTransfers(ctx context.Context, batchID string) ([]*store.Transfer, error) {
	return s.store.GetTransfersByBatchID(ctx, batchID)
}
