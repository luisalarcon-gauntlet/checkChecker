package settlement_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yourusername/mobile-check-deposit/internal/settlement"
)

func TestSettlementHandler_GenerateBatch_ResponseContainsID(t *testing.T) {
	_, settlementSvc, fundingSvc := setupSettlementTest(t)
	createFundsPostedTransfer(t, fundingSvc)

	handler := settlement.NewHandler(settlementSvc)

	req := httptest.NewRequest(http.MethodPost, "/api/settlement/generate", nil)
	rec := httptest.NewRecorder()
	handler.HandleGenerateBatch(rec, req)

	require.Equal(t, http.StatusCreated, rec.Code)

	var resp map[string]interface{}
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&resp))

	// The response must use "id" not "batch_id" for API consistency.
	assert.Contains(t, resp, "id", "response must contain 'id' field (not 'batch_id')")
	assert.NotContains(t, resp, "batch_id", "response must not use 'batch_id'; use 'id' instead")
	assert.NotEmpty(t, resp["id"], "id must be a non-empty UUID")
	assert.Contains(t, resp, "transfer_count")
	assert.Contains(t, resp, "total_amount")
	assert.Contains(t, resp, "file_path")
	assert.Contains(t, resp, "status")
	assert.Equal(t, "SUBMITTED", resp["status"])
}
