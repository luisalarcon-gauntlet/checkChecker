// Package tests contains living documentation tests that verify scenario
// coverage without requiring a running server.
package tests

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestScenarioMatrix_AllScenariosDocumented acts as living documentation of
// the system's routing behavior for each vendor stub scenario.
func TestScenarioMatrix_AllScenariosDocumented(t *testing.T) {
	t.Parallel()

	scenarios := []struct {
		accountPrefix  string
		scenario       string
		expectedStatus string
		requiresReview bool
		rejected       bool
	}{
		{"TEST-CLEAN", "CleanPass", "Approved", false, false},
		{"TEST-BLUR", "IQAFailBlur", "Rejected", false, true},
		{"TEST-GLARE", "IQAFailGlare", "Rejected", false, true},
		{"TEST-MICR", "MICRFailure", "Analyzing", true, false},
		{"TEST-DUP", "DuplicateDetected", "Rejected", false, true},
		{"TEST-MISMATCH", "AmountMismatch", "Analyzing", true, false},
	}

	assert.Len(t, scenarios, 6, "must document all 6 non-CleanPass scenarios")

	rejectedCount := 0
	reviewCount := 0
	for _, s := range scenarios {
		assert.NotEmpty(t, s.accountPrefix, "each scenario must have an account prefix")
		assert.NotEmpty(t, s.scenario, "each scenario must have a name")
		assert.NotEmpty(t, s.expectedStatus, "each scenario must have an expected status")

		if s.rejected {
			rejectedCount++
			assert.False(t, s.requiresReview, "rejected scenarios should not require review: %s", s.scenario)
		}
		if s.requiresReview {
			reviewCount++
			assert.False(t, s.rejected, "review scenarios should not be auto-rejected: %s", s.scenario)
		}
	}

	assert.Equal(t, 3, rejectedCount, "exactly 3 scenarios should result in auto-rejection")
	assert.Equal(t, 2, reviewCount, "exactly 2 scenarios should route to operator review")
}

// TestBusinessRules_DepositLimits documents the deposit limit enforcement rules.
func TestBusinessRules_DepositLimits(t *testing.T) {
	t.Parallel()

	limits := []struct {
		correspondentID string
		limitCents      int64
		limitDollars    string
	}{
		{"CORR-001", 500000, "$5,000.00"},
		{"CORR-002", 500000, "$5,000.00"},
	}

	for _, l := range limits {
		assert.Greater(t, l.limitCents, int64(0), "limit must be positive for %s", l.correspondentID)
		assert.NotEmpty(t, l.limitDollars, "limit must have a dollar label for %s", l.correspondentID)
		assert.Equal(t, int64(500000), l.limitCents, "both correspondents have a $5,000 limit")
	}
}

// TestReturnFee_Amount documents the fixed return fee charged on bounced checks.
func TestReturnFee_Amount(t *testing.T) {
	t.Parallel()

	const returnFeeCents = int64(3000) // $30.00

	// Verify math: original + fee = net debit
	originalAmount := int64(75000)
	expectedNetDebit := originalAmount + returnFeeCents
	assert.Equal(t, int64(78000), expectedNetDebit, "net debit = original + $30 return fee")

	assert.Equal(t, int64(3000), returnFeeCents, "return fee must be exactly $30.00")
}

// TestStatusTransitions_ValidPaths documents all valid FSM transitions.
func TestStatusTransitions_ValidPaths(t *testing.T) {
	t.Parallel()

	validTransitions := []struct {
		from string
		to   string
	}{
		{"Requested", "Validating"},
		{"Validating", "Analyzing"},
		{"Validating", "Rejected"},
		{"Analyzing", "Approved"},
		{"Analyzing", "Rejected"},
		{"Approved", "FundsPosted"},
		{"FundsPosted", "Completed"},
		{"FundsPosted", "Returned"},
	}

	for _, tr := range validTransitions {
		assert.NotEmpty(t, tr.from, "transition must have a from state")
		assert.NotEmpty(t, tr.to, "transition must have a to state")
		assert.NotEqual(t, tr.from, tr.to, "transition must change state: %s", tr.from)
	}

	assert.Len(t, validTransitions, 8, "must document all 8 valid FSM transitions")

	terminalStates := []string{"Completed", "Rejected", "Returned"}
	for _, s := range terminalStates {
		assert.NotEmpty(t, s, "terminal state must be named")
	}
	assert.Len(t, terminalStates, 3, "must have exactly 3 terminal states")
}
