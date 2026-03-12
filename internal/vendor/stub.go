package vendor

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	ScenarioIQAPass           = "IQAPass"
	ScenarioIQAFailBlur       = "IQAFailBlur"
	ScenarioIQAFailGlare      = "IQAFailGlare"
	ScenarioMICRFailure       = "MICRFailure"
	ScenarioDuplicateDetected = "DuplicateDetected"
	ScenarioAmountMismatch    = "AmountMismatch"
	ScenarioCleanPass         = "CleanPass"
)

// PrefixScenarioMap maps account ID prefixes to scenarios (documented for demo users).
var PrefixScenarioMap = map[string]string{
	"TEST-BLUR":     ScenarioIQAFailBlur,
	"TEST-GLARE":    ScenarioIQAFailGlare,
	"TEST-MICR":     ScenarioMICRFailure,
	"TEST-DUP":      ScenarioDuplicateDetected,
	"TEST-MISMATCH": ScenarioAmountMismatch,
	"TEST-CLEAN":    ScenarioCleanPass,
	"TEST-PASS":     ScenarioIQAPass,
}

type MICRData struct {
	RoutingNumber string `json:"routing_number"`
	AccountNumber string `json:"account_number"`
	CheckNumber   string `json:"check_number"`
	Raw           string `json:"raw"`
}

type VendorRequest struct {
	AccountID  string
	Amount     int64  // cents
	FrontImage []byte
	BackImage  []byte
	Scenario   string // optional direct override
}

type VendorResponse struct {
	TransactionID   string
	Scenario        string
	IQAPassed       bool
	IQAFailReason   string
	MICRData        MICRData
	MICRConfidence  float64
	OCRAmount       int64
	AmountMatch     bool
	DuplicateFlag   bool
	DuplicateOfID   string
	RiskScore       float64
	RiskIndicators  []string
	RequiresReview  bool
	Rejected        bool
	RejectionReason string
	ProcessedAt     time.Time
}

type Stub struct {
	defaultScenario string
}

func NewStub(defaultScenario string) *Stub {
	return &Stub{defaultScenario: defaultScenario}
}

func (s *Stub) Validate(_ context.Context, req VendorRequest) (*VendorResponse, error) {
	scenario := s.resolveScenario(req)
	return s.buildResponse(scenario, req), nil
}

// resolveScenario determines which scenario to use — priority: direct > prefix > default > CleanPass.
func (s *Stub) resolveScenario(req VendorRequest) string {
	if req.Scenario != "" {
		return req.Scenario
	}
	for prefix, scenario := range PrefixScenarioMap {
		if strings.HasPrefix(req.AccountID, prefix) {
			return scenario
		}
	}
	if s.defaultScenario != "" {
		return s.defaultScenario
	}
	return ScenarioCleanPass
}

// buildResponse constructs a deterministic VendorResponse for the given scenario.
func (s *Stub) buildResponse(scenario string, req VendorRequest) *VendorResponse {
	base := &VendorResponse{
		TransactionID: uuid.New().String(),
		Scenario:      scenario,
		ProcessedAt:   time.Now().UTC(),
		MICRData: MICRData{
			RoutingNumber: "021000021",
			AccountNumber: req.AccountID,
			CheckNumber:   "1001",
			Raw:           "021000021 " + req.AccountID + " 1001",
		},
	}

	switch scenario {
	case ScenarioCleanPass, ScenarioIQAPass:
		base.IQAPassed = true
		base.MICRConfidence = 0.98
		base.OCRAmount = req.Amount
		base.AmountMatch = true
		base.RiskScore = 0.05
		base.RiskIndicators = []string{}
		base.RequiresReview = false
		base.Rejected = false

	case ScenarioIQAFailBlur:
		base.IQAPassed = false
		base.IQAFailReason = "blur"
		base.Rejected = true
		base.RejectionReason = "image_quality_blur"

	case ScenarioIQAFailGlare:
		base.IQAPassed = false
		base.IQAFailReason = "glare"
		base.Rejected = true
		base.RejectionReason = "image_quality_glare"

	case ScenarioMICRFailure:
		base.IQAPassed = true
		base.MICRConfidence = 0.20
		base.OCRAmount = req.Amount
		base.AmountMatch = true
		base.RiskScore = 0.65
		base.RiskIndicators = []string{"micr_low_confidence"}
		base.RequiresReview = true

	case ScenarioDuplicateDetected:
		base.IQAPassed = true
		base.MICRConfidence = 0.97
		base.DuplicateFlag = true
		base.DuplicateOfID = "prev-txn-" + uuid.New().String()[:8]
		base.Rejected = true
		base.RejectionReason = "duplicate_check"
		base.RiskScore = 0.95
		base.RiskIndicators = []string{"duplicate_detected"}

	case ScenarioAmountMismatch:
		base.IQAPassed = true
		base.MICRConfidence = 0.96
		base.OCRAmount = req.Amount + 500 // OCR reads $5 more than entered
		base.AmountMatch = false
		base.RiskScore = 0.45
		base.RiskIndicators = []string{"amount_mismatch"}
		base.RequiresReview = true
	}

	return base
}
