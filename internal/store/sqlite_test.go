package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yourusername/mobile-check-deposit/internal/store"
)

func newTestStore(t *testing.T) *store.SQLiteStore {
	t.Helper()
	s, err := store.NewSQLiteStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })
	return s
}

func makeTransfer(accountID string, amount int64) *store.Transfer {
	now := time.Now().UTC()
	return &store.Transfer{
		ID:               uuid.New().String(),
		AccountID:        accountID,
		CorrespondentID:  "CORR-001",
		OmnibusAccountID: "OMNI-001",
		Amount:           amount,
		Status:           store.StatusRequested,
		EnteredAmount:    amount,
		SubmittedAt:      now,
		ProcessingDate:   now,
		UpdatedAt:        now,
	}
}

func TestSQLiteStore_CreateAndGetTransfer_RoundTrips(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	tr := makeTransfer("ACC-001", 150000)
	require.NoError(t, s.CreateTransfer(context.Background(), tr))

	got, err := s.GetTransfer(context.Background(), tr.ID)
	require.NoError(t, err)
	assert.Equal(t, tr.ID, got.ID)
	assert.Equal(t, int64(150000), got.Amount)
	assert.Equal(t, store.StatusRequested, got.Status)
}

func TestSQLiteStore_UpdateTransferStatus_ChangesStatus(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	tr := makeTransfer("ACC-002", 100000)
	require.NoError(t, s.CreateTransfer(context.Background(), tr))

	require.NoError(t, s.UpdateTransferStatus(context.Background(), tr.ID, store.StatusValidating, time.Now().UTC()))
	got, err := s.GetTransfer(context.Background(), tr.ID)
	require.NoError(t, err)
	assert.Equal(t, store.StatusValidating, got.Status)
}

func TestSQLiteStore_CreateLedgerEntry_StoresCorrectly(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	tr := makeTransfer("ACC-003", 200000)
	require.NoError(t, s.CreateTransfer(context.Background(), tr))

	entry := &store.LedgerEntry{
		ID:            uuid.New().String(),
		TransferID:    tr.ID,
		ToAccountID:   "ACC-003",
		FromAccountID: "OMNI-001",
		Type:          "MOVEMENT",
		Memo:          "FREE",
		SubType:       "DEPOSIT",
		TransferType:  "CHECK",
		Currency:      "USD",
		Amount:        200000,
		PostedAt:      time.Now().UTC(),
		IsReversal:    false,
	}
	require.NoError(t, s.CreateLedgerEntry(context.Background(), entry))

	entries, err := s.GetLedgerEntriesForTransfer(context.Background(), tr.ID)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, int64(200000), entries[0].Amount)
	assert.Equal(t, "DEPOSIT", entries[0].SubType)
}

func TestSQLiteStore_ListUnbatchedApprovedTransfers_ReturnsOnlyFundsPosted(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	processingDate := time.Now().UTC().Format("2006-01-02")

	posted := makeTransfer("ACC-004", 75000)
	posted.Status = store.StatusFundsPosted
	posted.ProcessingDate = time.Now().UTC()
	require.NoError(t, s.CreateTransfer(context.Background(), posted))

	completed := makeTransfer("ACC-005", 50000)
	completed.Status = store.StatusCompleted
	completed.ProcessingDate = time.Now().UTC()
	require.NoError(t, s.CreateTransfer(context.Background(), completed))

	results, err := s.ListUnbatchedApprovedTransfers(context.Background(), processingDate)
	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, posted.ID, results[0].ID)
}

func TestSQLiteStore_AuditLog_StoresAndRetrieves(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	entry := store.AuditLog{
		ID:         uuid.New().String(),
		EntityType: "transfer",
		EntityID:   "txn-123",
		Event:      "status_change:Requested→Validating",
		Detail:     `{"from":"Requested","to":"Validating"}`,
		ActorID:    "system",
		CreatedAt:  time.Now().UTC(),
	}
	require.NoError(t, s.CreateAuditLog(context.Background(), entry))

	logs, err := s.ListAuditLogs(context.Background(), "transfer", "txn-123")
	require.NoError(t, err)
	require.Len(t, logs, 1)
	assert.Equal(t, "status_change:Requested→Validating", logs[0].Event)
}

func TestSQLiteStore_ListAuditLogs_EmptyEntityID_ReturnsAllOfType(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	now := time.Now().UTC()

	entries := []store.AuditLog{
		{ID: uuid.New().String(), EntityType: "transfer", EntityID: "txn-001", Event: "event_a", ActorID: "system", CreatedAt: now},
		{ID: uuid.New().String(), EntityType: "transfer", EntityID: "txn-002", Event: "event_b", ActorID: "system", CreatedAt: now},
		{ID: uuid.New().String(), EntityType: "settlement", EntityID: "batch-001", Event: "batch_generated", ActorID: "system", CreatedAt: now},
	}
	for _, e := range entries {
		require.NoError(t, s.CreateAuditLog(context.Background(), e))
	}

	// Empty entityID should return all entries of the given type.
	logs, err := s.ListAuditLogs(context.Background(), "transfer", "")
	require.NoError(t, err)
	assert.Len(t, logs, 2, "should return all transfer audit logs when entityID is empty")

	allLogs, err := s.ListAuditLogs(context.Background(), "", "")
	require.NoError(t, err)
	assert.Len(t, allLogs, 3, "should return all logs when both entityType and entityID are empty")
}
