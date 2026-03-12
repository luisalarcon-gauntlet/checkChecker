//go:build integration

// Package tests contains end-to-end integration tests that run against a live server.
// Run with: go test ./tests/... -tags integration -v
// Requires: server running at http://localhost:8080 (or TEST_SERVER_URL env var)
package tests

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var baseURL = func() string {
	if u := os.Getenv("TEST_SERVER_URL"); u != "" {
		return u
	}
	return "http://localhost:8080"
}()

// submitDeposit is a shared helper that posts a multipart deposit form.
func submitDeposit(t *testing.T, accountID, correspondentID string, amount int64) map[string]interface{} {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	_ = w.WriteField("account_id", accountID)
	_ = w.WriteField("correspondent_id", correspondentID)
	_ = w.WriteField("amount", fmt.Sprintf("%d", amount))
	fw, _ := w.CreateFormFile("front_image", "front.jpg")
	_, _ = fw.Write([]byte("fake-front-image"))
	fw, _ = w.CreateFormFile("back_image", "back.jpg")
	_, _ = fw.Write([]byte("fake-back-image"))
	w.Close()

	resp, err := http.Post(baseURL+"/api/deposits", w.FormDataContentType(), &buf)
	require.NoError(t, err)
	defer resp.Body.Close()

	var result map[string]interface{}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&result))
	return result
}

func TestIntegration_HealthCheck(t *testing.T) {
	resp, err := http.Get(baseURL + "/health")
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, 200, resp.StatusCode)

	var body map[string]interface{}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	assert.Equal(t, "ok", body["status"])
	assert.Equal(t, "connected", body["db"])
}

func TestIntegration_HappyPath_FullEndToEnd(t *testing.T) {
	// 1. Submit clean deposit
	deposit := submitDeposit(t, "TEST-CLEAN-INT-001", "CORR-001", 150000)
	transferID, ok := deposit["id"].(string)
	require.True(t, ok, "response should contain transfer ID")
	assert.Equal(t, "Approved", deposit["status"])

	// 2. Post funds
	resp, err := http.Post(baseURL+"/api/deposits/"+transferID+"/post-funds", "application/json", nil)
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, 200, resp.StatusCode)

	// 3. Generate settlement (may already exist for today — 201 or 409 both acceptable)
	resp, err = http.Post(baseURL+"/api/settlement/generate", "application/json", nil)
	require.NoError(t, err)
	resp.Body.Close()

	// 4. Verify final status is FundsPosted or Completed
	resp, err = http.Get(baseURL + "/api/deposits/" + transferID)
	require.NoError(t, err)
	defer resp.Body.Close()
	var detail map[string]interface{}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&detail))
	tr := detail["transfer"].(map[string]interface{})
	status := tr["status"].(string)
	assert.Contains(t, []string{"FundsPosted", "Completed"}, status)
}

func TestIntegration_IQAFail_Blur_Rejected(t *testing.T) {
	deposit := submitDeposit(t, "TEST-BLUR-INT-001", "CORR-001", 100000)
	assert.Equal(t, "Rejected", deposit["status"])
}

func TestIntegration_IQAFail_Glare_Rejected(t *testing.T) {
	deposit := submitDeposit(t, "TEST-GLARE-INT-001", "CORR-001", 100000)
	assert.Equal(t, "Rejected", deposit["status"])
}

func TestIntegration_DuplicateDetected_Rejected(t *testing.T) {
	deposit := submitDeposit(t, "TEST-DUP-INT-001", "CORR-001", 100000)
	assert.Equal(t, "Rejected", deposit["status"])
}

func TestIntegration_OperatorWorkflow_MICRFailure_ReviewAndApprove(t *testing.T) {
	// Submit MICR failure → routes to review queue
	deposit := submitDeposit(t, "TEST-MICR-INT-001", "CORR-001", 200000)
	transferID, ok := deposit["id"].(string)
	require.True(t, ok)
	assert.Equal(t, "Analyzing", deposit["status"])

	// Verify it appears in review queue
	resp, err := http.Get(baseURL + "/api/operator/queue")
	require.NoError(t, err)
	defer resp.Body.Close()
	var queue []map[string]interface{}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&queue))

	found := false
	for _, item := range queue {
		tr, ok := item["transfer"].(map[string]interface{})
		if !ok {
			continue
		}
		if tr["id"] == transferID {
			found = true
		}
	}
	assert.True(t, found, "transfer should appear in review queue")

	// Approve it
	body, _ := json.Marshal(map[string]string{"operator_id": "OPS-INT-001", "notes": "MICR verified — integration test"})
	resp, err = http.Post(baseURL+"/api/operator/transfers/"+transferID+"/approve",
		"application/json", bytes.NewReader(body))
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, 200, resp.StatusCode)

	// Verify FundsPosted
	resp, err = http.Get(baseURL + "/api/deposits/" + transferID)
	require.NoError(t, err)
	defer resp.Body.Close()
	var detail map[string]interface{}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&detail))
	tr := detail["transfer"].(map[string]interface{})
	assert.Equal(t, "FundsPosted", tr["status"])
}

func TestIntegration_OperatorWorkflow_MICRFailure_ReviewAndReject(t *testing.T) {
	deposit := submitDeposit(t, "TEST-MICR-INT-002", "CORR-001", 200000)
	transferID, ok := deposit["id"].(string)
	require.True(t, ok)
	assert.Equal(t, "Analyzing", deposit["status"])

	body, _ := json.Marshal(map[string]string{
		"operator_id": "OPS-INT-001",
		"reason":      "Cannot verify MICR — integration test rejection",
	})
	resp, err := http.Post(baseURL+"/api/operator/transfers/"+transferID+"/reject",
		"application/json", bytes.NewReader(body))
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, 200, resp.StatusCode)

	resp, err = http.Get(baseURL + "/api/deposits/" + transferID)
	require.NoError(t, err)
	defer resp.Body.Close()
	var detail map[string]interface{}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&detail))
	tr := detail["transfer"].(map[string]interface{})
	assert.Equal(t, "Rejected", tr["status"])
}

func TestIntegration_ReturnReversal_CreatesLedgerEntries(t *testing.T) {
	// Create a FundsPosted transfer
	deposit := submitDeposit(t, "TEST-CLEAN-INT-002", "CORR-001", 75000)
	transferID, ok := deposit["id"].(string)
	require.True(t, ok)
	assert.Equal(t, "Approved", deposit["status"])

	resp, err := http.Post(baseURL+"/api/deposits/"+transferID+"/post-funds", "application/json", nil)
	require.NoError(t, err)
	resp.Body.Close()

	// Simulate return
	body, _ := json.Marshal(map[string]string{"reason": "NSF - integration test"})
	resp, err = http.Post(baseURL+"/api/deposits/"+transferID+"/simulate-return",
		"application/json", bytes.NewReader(body))
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, 200, resp.StatusCode)

	var result map[string]interface{}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&result))
	assert.Equal(t, float64(3000), result["return_fee"])
	assert.Equal(t, float64(78000), result["net_debit"]) // 75000 + 3000
}

func TestIntegration_DepositLimit_Rejected(t *testing.T) {
	// $6,000 exceeds the $5,000 limit
	deposit := submitDeposit(t, "TEST-CLEAN-INT-LIMIT", "CORR-001", 600000)
	assert.Equal(t, "Rejected", deposit["status"])
}

func TestIntegration_AmountMismatch_RoutesToReview(t *testing.T) {
	deposit := submitDeposit(t, "TEST-MISMATCH-INT-001", "CORR-001", 150000)
	assert.Equal(t, "Analyzing", deposit["status"])
}

func TestIntegration_AuditLog_RecordsStateChanges(t *testing.T) {
	deposit := submitDeposit(t, "TEST-CLEAN-INT-AUDIT", "CORR-001", 50000)
	transferID, ok := deposit["id"].(string)
	require.True(t, ok)

	resp, err := http.Get(baseURL + "/api/operator/audit-log/" + transferID)
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, 200, resp.StatusCode)

	var logs []interface{}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&logs))
	assert.NotEmpty(t, logs, "audit log should have entries for the transfer")
}

func TestIntegration_Settlement_ListBatches(t *testing.T) {
	resp, err := http.Get(baseURL + "/api/settlement/batches")
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, 200, resp.StatusCode)

	var batches []interface{}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&batches))
	// batches may be empty or have items — either is valid
	assert.NotNil(t, batches)
}
