package settlement_test

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yourusername/mobile-check-deposit/internal/funding"
	"github.com/yourusername/mobile-check-deposit/internal/settlement"
	"github.com/yourusername/mobile-check-deposit/internal/statemachine"
	"github.com/yourusername/mobile-check-deposit/internal/store"
	"github.com/yourusername/mobile-check-deposit/internal/vendor"
)

func setupSettlementTest(t *testing.T) (*store.SQLiteStore, *settlement.SettlementService, *funding.FundingService) {
	t.Helper()
	db, err := store.NewSQLiteStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	outputDir := t.TempDir()
	fsm := statemachine.New(db)
	stub := vendor.NewStub("")
	cfg := funding.CorrespondentConfig{
		"CORR-001": {OmnibusAccountID: "OMNI-001", DepositLimitCents: 500000},
	}
	fundingSvc := funding.NewFundingService(db, stub, fsm, cfg)
	settlementSvc := settlement.NewSettlementService(db, fsm, outputDir)
	return db, settlementSvc, fundingSvc
}

func createFundsPostedTransfer(t *testing.T, fundingSvc *funding.FundingService) *store.Transfer {
	t.Helper()
	req := funding.DepositRequest{
		AccountID:       "TEST-CLEAN-001",
		CorrespondentID: "CORR-001",
		Amount:          150000,
		FrontImage:      []byte("fake-front"),
		BackImage:       []byte("fake-back"),
	}
	transfer, err := fundingSvc.ProcessDeposit(context.Background(), req)
	require.NoError(t, err)
	require.Equal(t, store.StatusApproved, transfer.Status)

	err = fundingSvc.PostFunds(context.Background(), transfer.ID)
	require.NoError(t, err)
	return transfer
}

func TestSettlementService_GenerateBatch_CreatesBatchWithCorrectTotals(t *testing.T) {
	// NOTE: not parallel — modifies shared processing date state
	db, settlementSvc, fundingSvc := setupSettlementTest(t)
	_ = db

	// Create 2 FundsPosted transfers
	t1 := createFundsPostedTransfer(t, fundingSvc)
	_ = t1
	t2req := funding.DepositRequest{
		AccountID:       "TEST-CLEAN-002",
		CorrespondentID: "CORR-001",
		Amount:          250000,
		FrontImage:      []byte("fake-front"),
		BackImage:       []byte("fake-back"),
	}
	t2, err := fundingSvc.ProcessDeposit(context.Background(), t2req)
	require.NoError(t, err)
	require.NoError(t, fundingSvc.PostFunds(context.Background(), t2.ID))

	batch, err := settlementSvc.GenerateBatch(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 2, batch.TransferCount)
	assert.Equal(t, int64(400000), batch.TotalAmount) // 150000 + 250000
	assert.Equal(t, "SUBMITTED", batch.Status)
	assert.NotEmpty(t, batch.FilePath)
}

func TestSettlementService_GenerateBatch_FileContainsCorrectStructure(t *testing.T) {
	_, settlementSvc, fundingSvc := setupSettlementTest(t)

	createFundsPostedTransfer(t, fundingSvc)

	batch, err := settlementSvc.GenerateBatch(context.Background())
	require.NoError(t, err)

	fileBytes, err := os.ReadFile(batch.FilePath)
	require.NoError(t, err)

	var x9File map[string]interface{}
	require.NoError(t, json.Unmarshal(fileBytes, &x9File))

	assert.Contains(t, x9File, "file_header")
	assert.Contains(t, x9File, "cash_letter_header")
	assert.Contains(t, x9File, "bundles")
	assert.Contains(t, x9File, "file_control")

	fileHeader := x9File["file_header"].(map[string]interface{})
	assert.Equal(t, "01", fileHeader["record_type"])

	bundles := x9File["bundles"].([]interface{})
	require.Len(t, bundles, 1)
	bundle := bundles[0].(map[string]interface{})
	checks := bundle["checks"].([]interface{})
	assert.Len(t, checks, 1)
}

func TestSettlementService_GenerateBatch_TransitionsToCompleted(t *testing.T) {
	db, settlementSvc, fundingSvc := setupSettlementTest(t)

	transfer := createFundsPostedTransfer(t, fundingSvc)

	_, err := settlementSvc.GenerateBatch(context.Background())
	require.NoError(t, err)

	updated, err := db.GetTransfer(context.Background(), transfer.ID)
	require.NoError(t, err)
	assert.Equal(t, store.StatusCompleted, updated.Status)
	assert.NotEmpty(t, updated.SettlementBatchID)
}

func TestSettlementService_GenerateBatch_NoEligibleDeposits_ReturnsError(t *testing.T) {
	_, settlementSvc, _ := setupSettlementTest(t)

	_, err := settlementSvc.GenerateBatch(context.Background())
	assert.ErrorIs(t, err, settlement.ErrNoBatchableDeposits)
}

func TestSettlementService_GenerateBatch_ExcludesRejectedDeposits(t *testing.T) {
	db, settlementSvc, fundingSvc := setupSettlementTest(t)
	_ = db

	// Rejected transfer should NOT be in batch (IQA blur scenario → Rejected status)
	rejReq := funding.DepositRequest{
		AccountID:       "TEST-BLUR-001",
		CorrespondentID: "CORR-001",
		Amount:          100000,
		FrontImage:      []byte("fake-front"),
		BackImage:       []byte("fake-back"),
	}
	rejected, err := fundingSvc.ProcessDeposit(context.Background(), rejReq)
	require.NoError(t, err)
	assert.Equal(t, store.StatusRejected, rejected.Status)

	// Only the clean transfer should appear in the batch
	createFundsPostedTransfer(t, fundingSvc)

	batch, err := settlementSvc.GenerateBatch(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, batch.TransferCount)
}

func TestSettlementService_AcknowledgeBatch_UpdatesStatus(t *testing.T) {
	_, settlementSvc, fundingSvc := setupSettlementTest(t)
	createFundsPostedTransfer(t, fundingSvc)

	batch, err := settlementSvc.GenerateBatch(context.Background())
	require.NoError(t, err)

	err = settlementSvc.AcknowledgeBatch(context.Background(), batch.ID)
	require.NoError(t, err)

	updated, err := settlementSvc.GetBatch(context.Background(), batch.ID)
	require.NoError(t, err)
	assert.Equal(t, "ACKNOWLEDGED", updated.Status)
	assert.NotNil(t, updated.AcknowledgedAt)
}
