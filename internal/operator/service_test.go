package operator_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/yourusername/mobile-check-deposit/internal/funding"
	"github.com/yourusername/mobile-check-deposit/internal/operator"
	"github.com/yourusername/mobile-check-deposit/internal/statemachine"
	"github.com/yourusername/mobile-check-deposit/internal/store"
	"github.com/yourusername/mobile-check-deposit/internal/vendor"
)

func setupOperatorTest(t *testing.T) (*store.SQLiteStore, *operator.OperatorService, *funding.FundingService) {
	t.Helper()
	db, err := store.NewSQLiteStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	stub := vendor.NewStub("")
	fsm := statemachine.New(db)
	cfg := funding.CorrespondentConfig{
		"CORR-001": {OmnibusAccountID: "OMNI-001", DepositLimitCents: 500000},
	}
	fundingSvc := funding.NewFundingService(db, stub, fsm, cfg)
	opSvc := operator.NewOperatorService(db, fsm, fundingSvc)
	return db, opSvc, fundingSvc
}

func createReviewableTransfer(t *testing.T, fundingSvc *funding.FundingService) *store.Transfer {
	t.Helper()
	// MICR failure routes to review queue
	req := funding.DepositRequest{
		AccountID:       "TEST-MICR-001",
		CorrespondentID: "CORR-001",
		Amount:          200000,
		FrontImage:      []byte("fake-front"),
		BackImage:       []byte("fake-back"),
	}
	transfer, err := fundingSvc.ProcessDeposit(context.Background(), req)
	require.NoError(t, err)
	require.Equal(t, store.StatusAnalyzing, transfer.Status)
	return transfer
}

func TestOperatorService_GetReviewQueue_ReturnsAnalyzingTransfers(t *testing.T) {
	t.Parallel()
	_, opSvc, fundingSvc := setupOperatorTest(t)

	createReviewableTransfer(t, fundingSvc)

	queue, err := opSvc.GetReviewQueue(context.Background(), operator.ReviewFilters{})
	require.NoError(t, err)
	assert.NotEmpty(t, queue)
	assert.Equal(t, store.StatusAnalyzing, queue[0].Transfer.Status)
}

func TestOperatorService_ApproveTransfer_TransitionsToFundsPosted_AndLogsAction(t *testing.T) {
	t.Parallel()
	db, opSvc, fundingSvc := setupOperatorTest(t)

	transfer := createReviewableTransfer(t, fundingSvc)

	err := opSvc.ApproveTransfer(context.Background(), operator.ApproveRequest{
		TransferID: transfer.ID,
		OperatorID: "OPS-001",
		Notes:      "MICR verified manually",
	})
	require.NoError(t, err)

	// Verify transfer status is FundsPosted (approve → post funds in one step)
	updated, err := db.GetTransfer(context.Background(), transfer.ID)
	require.NoError(t, err)
	assert.Equal(t, store.StatusFundsPosted, updated.Status)

	// Verify operator action was logged
	actions, err := db.ListOperatorActions(context.Background(), transfer.ID)
	require.NoError(t, err)
	require.Len(t, actions, 1)
	assert.Equal(t, "APPROVE", actions[0].Action)
	assert.Equal(t, "OPS-001", actions[0].OperatorID)

	// Verify ledger entry was created by PostFunds
	entries, err := db.GetLedgerEntriesForTransfer(context.Background(), transfer.ID)
	require.NoError(t, err)
	assert.Len(t, entries, 1)
}

func TestOperatorService_RejectTransfer_TransitionsToRejected_AndLogsAction(t *testing.T) {
	t.Parallel()
	db, opSvc, fundingSvc := setupOperatorTest(t)

	transfer := createReviewableTransfer(t, fundingSvc)

	err := opSvc.RejectTransfer(context.Background(), operator.RejectRequest{
		TransferID: transfer.ID,
		OperatorID: "OPS-002",
		Reason:     "check appears altered",
	})
	require.NoError(t, err)

	updated, err := db.GetTransfer(context.Background(), transfer.ID)
	require.NoError(t, err)
	assert.Equal(t, store.StatusRejected, updated.Status)

	actions, err := db.ListOperatorActions(context.Background(), transfer.ID)
	require.NoError(t, err)
	require.Len(t, actions, 1)
	assert.Equal(t, "REJECT", actions[0].Action)
	assert.Equal(t, "check appears altered", actions[0].Reason)
}

func TestOperatorService_RejectTransfer_EmptyReason_ReturnsError(t *testing.T) {
	t.Parallel()
	_, opSvc, fundingSvc := setupOperatorTest(t)
	transfer := createReviewableTransfer(t, fundingSvc)

	err := opSvc.RejectTransfer(context.Background(), operator.RejectRequest{
		TransferID: transfer.ID,
		OperatorID: "OPS-003",
		Reason:     "", // empty reason must be rejected
	})
	assert.Error(t, err)
	assert.ErrorIs(t, err, operator.ErrReasonRequired)
}

func TestOperatorService_GetReviewQueue_ExcludesNonReviewTransfers(t *testing.T) {
	t.Parallel()
	_, opSvc, fundingSvc := setupOperatorTest(t)

	// Clean check — goes straight to Approved, not in review queue
	cleanReq := funding.DepositRequest{
		AccountID:       "TEST-CLEAN-099",
		CorrespondentID: "CORR-001",
		Amount:          100000,
		FrontImage:      []byte("fake-front"),
		BackImage:       []byte("fake-back"),
	}
	transfer, err := fundingSvc.ProcessDeposit(context.Background(), cleanReq)
	require.NoError(t, err)
	require.Equal(t, store.StatusApproved, transfer.Status)

	queue, err := opSvc.GetReviewQueue(context.Background(), operator.ReviewFilters{})
	require.NoError(t, err)
	for _, item := range queue {
		assert.NotEqual(t, transfer.ID, item.Transfer.ID)
	}
}
