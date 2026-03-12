package vendor_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/yourusername/mobile-check-deposit/internal/vendor"
)

func makeRequest(accountID string, amount int64) vendor.VendorRequest {
	return vendor.VendorRequest{
		AccountID:  accountID,
		Amount:     amount,
		FrontImage: []byte("fake-front-image"),
		BackImage:  []byte("fake-back-image"),
	}
}

func TestVendorStub_CleanPass_ReturnsAllGreen(t *testing.T) {
	t.Parallel()
	stub := vendor.NewStub("")
	resp, err := stub.Validate(context.Background(), makeRequest("TEST-CLEAN-001", 150000))
	require.NoError(t, err)
	assert.True(t, resp.IQAPassed)
	assert.True(t, resp.AmountMatch)
	assert.False(t, resp.RequiresReview)
	assert.False(t, resp.Rejected)
	assert.Greater(t, resp.MICRConfidence, 0.9)
	assert.NotEmpty(t, resp.TransactionID)
}

func TestVendorStub_IQAFailBlur_RejectsWithBlurReason(t *testing.T) {
	t.Parallel()
	stub := vendor.NewStub("")
	resp, err := stub.Validate(context.Background(), makeRequest("TEST-BLUR-001", 100000))
	require.NoError(t, err)
	assert.False(t, resp.IQAPassed)
	assert.Equal(t, "blur", resp.IQAFailReason)
	assert.True(t, resp.Rejected)
}

func TestVendorStub_IQAFailGlare_RejectsWithGlareReason(t *testing.T) {
	t.Parallel()
	stub := vendor.NewStub("")
	resp, err := stub.Validate(context.Background(), makeRequest("TEST-GLARE-001", 100000))
	require.NoError(t, err)
	assert.False(t, resp.IQAPassed)
	assert.Equal(t, "glare", resp.IQAFailReason)
	assert.True(t, resp.Rejected)
}

func TestVendorStub_MICRFailure_RequiresReview(t *testing.T) {
	t.Parallel()
	stub := vendor.NewStub("")
	resp, err := stub.Validate(context.Background(), makeRequest("TEST-MICR-001", 200000))
	require.NoError(t, err)
	assert.True(t, resp.IQAPassed)
	assert.True(t, resp.RequiresReview)
	assert.Less(t, resp.MICRConfidence, 0.5)
	assert.Contains(t, resp.RiskIndicators, "micr_low_confidence")
}

func TestVendorStub_DuplicateDetected_RejectsWithDuplicateReason(t *testing.T) {
	t.Parallel()
	stub := vendor.NewStub("")
	resp, err := stub.Validate(context.Background(), makeRequest("TEST-DUP-001", 150000))
	require.NoError(t, err)
	assert.True(t, resp.DuplicateFlag)
	assert.True(t, resp.Rejected)
	assert.Equal(t, "duplicate_check", resp.RejectionReason)
}

func TestVendorStub_AmountMismatch_RequiresReview(t *testing.T) {
	t.Parallel()
	stub := vendor.NewStub("")
	resp, err := stub.Validate(context.Background(), makeRequest("TEST-MISMATCH-001", 150000))
	require.NoError(t, err)
	assert.True(t, resp.IQAPassed)
	assert.False(t, resp.AmountMatch)
	assert.True(t, resp.RequiresReview)
	assert.NotEqual(t, int64(150000), resp.OCRAmount)
	assert.Contains(t, resp.RiskIndicators, "amount_mismatch")
}

func TestVendorStub_HeaderOverride_UsesHeaderScenario(t *testing.T) {
	t.Parallel()
	stub := vendor.NewStub("")
	req := makeRequest("ACC-REGULAR-001", 100000)
	req.Scenario = "IQAFailBlur" // direct override
	resp, err := stub.Validate(context.Background(), req)
	require.NoError(t, err)
	assert.False(t, resp.IQAPassed)
	assert.Equal(t, "blur", resp.IQAFailReason)
}

func TestVendorStub_DefaultScenario_FallsBackToCleanPass(t *testing.T) {
	t.Parallel()
	stub := vendor.NewStub("") // no default
	resp, err := stub.Validate(context.Background(), makeRequest("ACC-UNKNOWN-999", 100000))
	require.NoError(t, err)
	assert.True(t, resp.IQAPassed)
	assert.False(t, resp.Rejected)
}

func TestVendorStub_TransactionID_UniquePerRequest(t *testing.T) {
	t.Parallel()
	stub := vendor.NewStub("")
	r1, _ := stub.Validate(context.Background(), makeRequest("TEST-CLEAN-001", 100000))
	r2, _ := stub.Validate(context.Background(), makeRequest("TEST-CLEAN-002", 100000))
	assert.NotEqual(t, r1.TransactionID, r2.TransactionID)
}
