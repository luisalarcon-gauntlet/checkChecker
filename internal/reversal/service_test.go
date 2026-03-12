package reversal_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yourusername/mobile-check-deposit/internal/funding"
	"github.com/yourusername/mobile-check-deposit/internal/reversal"
	"github.com/yourusername/mobile-check-deposit/internal/statemachine"
	"github.com/yourusername/mobile-check-deposit/internal/store"
	"github.com/yourusername/mobile-check-deposit/internal/vendor"
)

func setupReversalTest(t *testing.T) (*store.SQLiteStore, *reversal.ReversalService, *funding.FundingService) {
	t.Helper()
	db, err := store.NewSQLiteStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	fsm := statemachine.New(db)
	stub := vendor.NewStub("")
	cfg := funding.CorrespondentConfig{
		"CORR-001": {OmnibusAccountID: "OMNI-001", DepositLimitCents: 500000},
	}
	fundingSvc := funding.NewFundingService(db, stub, fsm, cfg)
	reversalSvc := reversal.NewReversalService(db, fsm)
	return db, reversalSvc, fundingSvc
}

func createFundsPostedTransfer(t *testing.T, fundingSvc *funding.FundingService, amount int64) *store.Transfer {
	t.Helper()
	req := funding.DepositRequest{
		AccountID:       "TEST-CLEAN-001",
		CorrespondentID: "CORR-001",
		Amount:          amount,
		FrontImage:      []byte("fake-front"),
		BackImage:       []byte("fake-back"),
	}
	transfer, err := fundingSvc.ProcessDeposit(context.Background(), req)
	require.NoError(t, err)
	require.Equal(t, store.StatusApproved, transfer.Status)
	require.NoError(t, fundingSvc.PostFunds(context.Background(), transfer.ID))
	return transfer
}

func TestReversalService_ProcessReturn_CreatesReversalAndFeeEntries(t *testing.T) {
	t.Parallel()
	db, reversalSvc, fundingSvc := setupReversalTest(t)
	_ = db

	transfer := createFundsPostedTransfer(t, fundingSvc, 150000) // $1,500

	result, err := reversalSvc.ProcessReturn(context.Background(), transfer.ID, "NSF - insufficient funds")
	require.NoError(t, err)

	assert.Equal(t, int64(150000), result.OriginalAmount)
	assert.Equal(t, int64(150000), result.ReversalAmount)
	assert.Equal(t, int64(3000), result.ReturnFee)    // $30.00
	assert.Equal(t, int64(153000), result.NetDebit)   // $1,530.00
	assert.NotEmpty(t, result.ReversalEntryID)
	assert.NotEmpty(t, result.FeeEntryID)
}

func TestReversalService_ProcessReturn_CreatesCorrectLedgerEntries(t *testing.T) {
	t.Parallel()
	db, reversalSvc, fundingSvc := setupReversalTest(t)

	transfer := createFundsPostedTransfer(t, fundingSvc, 200000)

	_, err := reversalSvc.ProcessReturn(context.Background(), transfer.ID, "NSF")
	require.NoError(t, err)

	entries, err := db.GetLedgerEntriesForTransfer(context.Background(), transfer.ID)
	require.NoError(t, err)

	// Should have: 1 DEPOSIT (from PostFunds) + 1 REVERSAL + 1 RETURN_FEE
	require.Len(t, entries, 3)

	var deposit, rev, fee *store.LedgerEntry
	for _, e := range entries {
		switch e.SubType {
		case "DEPOSIT":
			deposit = e
		case "REVERSAL":
			rev = e
		case "RETURN_FEE":
			fee = e
		}
	}

	require.NotNil(t, deposit, "DEPOSIT entry must exist")
	require.NotNil(t, rev, "REVERSAL entry must exist")
	require.NotNil(t, fee, "RETURN_FEE entry must exist")

	// Reversal: debit investor, credit omnibus
	assert.Equal(t, int64(200000), rev.Amount)
	assert.Equal(t, "TEST-CLEAN-001", rev.FromAccountID) // debits investor
	assert.Equal(t, "OMNI-001", rev.ToAccountID)         // credits omnibus
	assert.True(t, rev.IsReversal)

	// Fee: debit investor, credit fee account
	assert.Equal(t, int64(3000), fee.Amount)
	assert.Equal(t, "TEST-CLEAN-001", fee.FromAccountID)
	assert.Equal(t, "FEE-ACCOUNT", fee.ToAccountID)
	assert.False(t, fee.IsReversal)
}

func TestReversalService_ProcessReturn_TransitionsToReturned(t *testing.T) {
	t.Parallel()
	db, reversalSvc, fundingSvc := setupReversalTest(t)

	transfer := createFundsPostedTransfer(t, fundingSvc, 75000)

	_, err := reversalSvc.ProcessReturn(context.Background(), transfer.ID, "account closed")
	require.NoError(t, err)

	updated, err := db.GetTransfer(context.Background(), transfer.ID)
	require.NoError(t, err)
	assert.Equal(t, store.StatusReturned, updated.Status)
	assert.Equal(t, int64(3000), updated.ReturnFee)
}

func TestReversalService_ProcessReturn_FeeIsAlways30Dollars(t *testing.T) {
	t.Parallel()
	amounts := []int64{5000, 50000, 500000} // $50, $500, $5000
	for _, amount := range amounts {
		db, reversalSvc, fundingSvc := setupReversalTest(t)
		_ = db
		transfer := createFundsPostedTransfer(t, fundingSvc, amount)
		result, err := reversalSvc.ProcessReturn(context.Background(), transfer.ID, "NSF")
		require.NoError(t, err)
		assert.Equal(t, int64(3000), result.ReturnFee,
			"return fee must always be $30 regardless of deposit amount %d", amount)
	}
}
