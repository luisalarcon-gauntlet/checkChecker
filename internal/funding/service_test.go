package funding_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yourusername/mobile-check-deposit/internal/funding"
	"github.com/yourusername/mobile-check-deposit/internal/statemachine"
	"github.com/yourusername/mobile-check-deposit/internal/store"
	"github.com/yourusername/mobile-check-deposit/internal/vendor"
)

// --- Test helpers ---

func newTestFundingService(t *testing.T, db *store.SQLiteStore) *funding.FundingService {
	t.Helper()
	stub := vendor.NewStub("")
	fsm := statemachine.New(db)
	cfg := funding.CorrespondentConfig{
		"CORR-001": {OmnibusAccountID: "OMNI-001", DepositLimitCents: 500000},
	}
	return funding.NewFundingService(db, stub, fsm, cfg)
}

func newTestDB(t *testing.T) *store.SQLiteStore {
	t.Helper()
	s, err := store.NewSQLiteStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })
	return s
}

func makeDepositReq(accountID, correspondentID string, amount int64) funding.DepositRequest {
	return funding.DepositRequest{
		AccountID:       accountID,
		CorrespondentID: correspondentID,
		Amount:          amount,
		FrontImage:      []byte("fake-front"),
		BackImage:       []byte("fake-back"),
	}
}

// --- Tests ---

func TestFundingService_ProcessDeposit_CleanCheck_TransitionsToApproved(t *testing.T) {
	t.Parallel()
	db := newTestDB(t)
	svc := newTestFundingService(t, db)

	req := makeDepositReq("TEST-CLEAN-001", "CORR-001", 150000)
	transfer, err := svc.ProcessDeposit(context.Background(), req)
	require.NoError(t, err)
	assert.NotEmpty(t, transfer.ID)
	assert.Equal(t, store.StatusApproved, transfer.Status)
	assert.Equal(t, int64(150000), transfer.Amount)
}

func TestFundingService_ProcessDeposit_IQAFailBlur_ReturnsRejected(t *testing.T) {
	t.Parallel()
	db := newTestDB(t)
	svc := newTestFundingService(t, db)

	req := makeDepositReq("TEST-BLUR-001", "CORR-001", 100000)
	transfer, err := svc.ProcessDeposit(context.Background(), req)
	require.NoError(t, err) // ProcessDeposit returns transfer even on rejection
	assert.Equal(t, store.StatusRejected, transfer.Status)
}

func TestFundingService_ProcessDeposit_AmountExceedsLimit_RejectsDeposit(t *testing.T) {
	t.Parallel()
	db := newTestDB(t)
	svc := newTestFundingService(t, db)

	req := makeDepositReq("TEST-CLEAN-002", "CORR-001", 600000) // $6,000 — over limit
	transfer, err := svc.ProcessDeposit(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, store.StatusRejected, transfer.Status)
	assert.Contains(t, transfer.Notes, "deposit_limit")
}

func TestFundingService_ProcessDeposit_UnknownCorrespondent_ReturnsError(t *testing.T) {
	t.Parallel()
	db := newTestDB(t)
	svc := newTestFundingService(t, db)

	req := makeDepositReq("TEST-CLEAN-003", "CORR-UNKNOWN", 100000)
	_, err := svc.ProcessDeposit(context.Background(), req)
	assert.ErrorIs(t, err, funding.ErrUnknownCorrespondent)
}

func TestFundingService_ProcessDeposit_MICRFailure_TransitionsToAnalyzing(t *testing.T) {
	t.Parallel()
	db := newTestDB(t)
	svc := newTestFundingService(t, db)

	req := makeDepositReq("TEST-MICR-001", "CORR-001", 200000)
	transfer, err := svc.ProcessDeposit(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, store.StatusAnalyzing, transfer.Status)
	assert.True(t, transfer.RequiresReview)
}

func TestFundingService_ProcessDeposit_AmountMismatch_TransitionsToAnalyzing(t *testing.T) {
	t.Parallel()
	db := newTestDB(t)
	svc := newTestFundingService(t, db)

	req := makeDepositReq("TEST-MISMATCH-001", "CORR-001", 150000)
	transfer, err := svc.ProcessDeposit(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, store.StatusAnalyzing, transfer.Status)
	assert.True(t, transfer.RequiresReview)
}

func TestFundingService_PostFunds_ApprovedTransfer_CreatesLedgerEntry(t *testing.T) {
	t.Parallel()
	db := newTestDB(t)
	svc := newTestFundingService(t, db)

	req := makeDepositReq("TEST-CLEAN-004", "CORR-001", 250000)
	transfer, err := svc.ProcessDeposit(context.Background(), req)
	require.NoError(t, err)
	require.Equal(t, store.StatusApproved, transfer.Status)

	err = svc.PostFunds(context.Background(), transfer.ID)
	require.NoError(t, err)

	// Verify ledger entry was created
	entries, err := db.GetLedgerEntriesForTransfer(context.Background(), transfer.ID)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, int64(250000), entries[0].Amount)
	assert.Equal(t, "DEPOSIT", entries[0].SubType)
	assert.Equal(t, "TEST-CLEAN-004", entries[0].ToAccountID)
	assert.Equal(t, "OMNI-001", entries[0].FromAccountID)

	// Verify status updated to FundsPosted
	updated, err := db.GetTransfer(context.Background(), transfer.ID)
	require.NoError(t, err)
	assert.Equal(t, store.StatusFundsPosted, updated.Status)
}

func TestFundingService_ProcessDeposit_SetsProcessingDate(t *testing.T) {
	t.Parallel()
	db := newTestDB(t)
	svc := newTestFundingService(t, db)

	req := makeDepositReq("TEST-CLEAN-005", "CORR-001", 100000)
	transfer, err := svc.ProcessDeposit(context.Background(), req)
	require.NoError(t, err)
	assert.False(t, transfer.ProcessingDate.IsZero())
}
