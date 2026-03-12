package statemachine_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yourusername/mobile-check-deposit/internal/statemachine"
	"github.com/yourusername/mobile-check-deposit/internal/store"
)

// mockStore implements just what the FSM needs.
type mockStore struct {
	status    store.TransferStatus
	updateErr error
	auditLogs []store.AuditLog
}

func (m *mockStore) GetTransfer(_ context.Context, id string) (*store.Transfer, error) {
	return &store.Transfer{ID: id, Status: m.status}, nil
}

func (m *mockStore) UpdateTransferStatus(_ context.Context, id string, s store.TransferStatus, _ interface{}) error {
	m.status = s
	return m.updateErr
}

func (m *mockStore) CreateAuditLog(_ context.Context, a store.AuditLog) error {
	m.auditLogs = append(m.auditLogs, a)
	return nil
}

func TestFSM_ValidTransition_RequestedToValidating_Succeeds(t *testing.T) {
	t.Parallel()
	ms := &mockStore{status: store.StatusRequested}
	fsm := statemachine.New(ms)
	err := fsm.Transition(context.Background(), "txn-1", store.StatusValidating, "system", "starting validation")
	require.NoError(t, err)
	assert.Equal(t, store.StatusValidating, ms.status)
}

func TestFSM_InvalidTransition_CompletedToApproved_ReturnsError(t *testing.T) {
	t.Parallel()
	ms := &mockStore{status: store.StatusCompleted}
	fsm := statemachine.New(ms)
	err := fsm.Transition(context.Background(), "txn-1", store.StatusApproved, "system", "")
	assert.ErrorIs(t, err, statemachine.ErrInvalidTransition)
}

func TestFSM_InvalidTransition_RejectedToAnything_ReturnsError(t *testing.T) {
	t.Parallel()
	ms := &mockStore{status: store.StatusRejected}
	fsm := statemachine.New(ms)
	for _, target := range []store.TransferStatus{
		store.StatusRequested, store.StatusValidating, store.StatusAnalyzing,
		store.StatusApproved, store.StatusFundsPosted, store.StatusCompleted,
	} {
		err := fsm.Transition(context.Background(), "txn-1", target, "system", "")
		assert.ErrorIs(t, err, statemachine.ErrInvalidTransition, "should block transition to %s", target)
	}
}

func TestFSM_Transition_WritesAuditLog(t *testing.T) {
	t.Parallel()
	ms := &mockStore{status: store.StatusRequested}
	fsm := statemachine.New(ms)
	err := fsm.Transition(context.Background(), "txn-1", store.StatusValidating, "system", "test")
	require.NoError(t, err)
	require.Len(t, ms.auditLogs, 1)
	assert.Equal(t, "transfer", ms.auditLogs[0].EntityType)
	assert.Equal(t, "txn-1", ms.auditLogs[0].EntityID)
}

func TestFSM_AllValidTransitions_Succeed(t *testing.T) {
	t.Parallel()
	validPaths := []struct{ from, to store.TransferStatus }{
		{store.StatusRequested, store.StatusValidating},
		{store.StatusValidating, store.StatusAnalyzing},
		{store.StatusValidating, store.StatusRejected},
		{store.StatusAnalyzing, store.StatusApproved},
		{store.StatusAnalyzing, store.StatusRejected},
		{store.StatusApproved, store.StatusFundsPosted},
		{store.StatusApproved, store.StatusRejected},
		{store.StatusFundsPosted, store.StatusCompleted},
		{store.StatusFundsPosted, store.StatusReturned},
	}
	for _, p := range validPaths {
		ms := &mockStore{status: p.from}
		fsm := statemachine.New(ms)
		err := fsm.Transition(context.Background(), "txn-1", p.to, "system", "test")
		assert.NoError(t, err, "valid transition %s→%s should succeed", p.from, p.to)
	}
}
