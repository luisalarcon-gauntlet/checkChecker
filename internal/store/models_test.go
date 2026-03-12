package store_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/yourusername/mobile-check-deposit/internal/store"
)

func TestTransferStatus_Constants_AllDefined(t *testing.T) {
	statuses := []store.TransferStatus{
		store.StatusRequested,
		store.StatusValidating,
		store.StatusAnalyzing,
		store.StatusApproved,
		store.StatusFundsPosted,
		store.StatusCompleted,
		store.StatusRejected,
		store.StatusReturned,
	}
	seen := make(map[store.TransferStatus]bool)
	for _, s := range statuses {
		assert.False(t, seen[s], "duplicate status: %s", s)
		seen[s] = true
	}
	assert.Len(t, seen, 8)
}

func TestFormatDollars_Cents_FormatsCorrectly(t *testing.T) {
	cases := []struct {
		cents    int64
		expected string
	}{
		{150000, "$1500.00"},
		{3000, "$30.00"},
		{500000, "$5000.00"},
		{99, "$0.99"},
		{0, "$0.00"},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.expected, store.FormatDollars(tc.cents))
	}
}

func TestNewTransfer_Fields_SetCorrectly(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	tr := &store.Transfer{
		AccountID:       "ACC-001",
		CorrespondentID: "CORR-001",
		Amount:          150000,
		Status:          store.StatusRequested,
		SubmittedAt:     now,
		ProcessingDate:  now,
		UpdatedAt:       now,
	}
	assert.Equal(t, int64(150000), tr.Amount)
	assert.Equal(t, store.StatusRequested, tr.Status)
	assert.Equal(t, "CORR-001", tr.CorrespondentID)
}
