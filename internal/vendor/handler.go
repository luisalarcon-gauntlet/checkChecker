package vendor

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"
)

// ScenarioInfo describes a test scenario for the /api/vendor/scenarios endpoint.
type ScenarioInfo struct {
	Name        string `json:"name"`
	Prefix      string `json:"prefix,omitempty"`
	Description string `json:"description"`
}

var scenarioDescriptions = []ScenarioInfo{
	{Name: ScenarioCleanPass, Prefix: "TEST-CLEAN", Description: "All checks pass, IQA green, MICR high confidence, amount matches."},
	{Name: ScenarioIQAPass, Prefix: "TEST-PASS", Description: "Alias for CleanPass — explicit IQA pass scenario."},
	{Name: ScenarioIQAFailBlur, Prefix: "TEST-BLUR", Description: "Check image is too blurry; IQA fails, deposit rejected."},
	{Name: ScenarioIQAFailGlare, Prefix: "TEST-GLARE", Description: "Check image has glare; IQA fails, deposit rejected."},
	{Name: ScenarioMICRFailure, Prefix: "TEST-MICR", Description: "MICR line unreadable; IQA passes but requires manual review."},
	{Name: ScenarioDuplicateDetected, Prefix: "TEST-DUP", Description: "Duplicate check detected; deposit rejected."},
	{Name: ScenarioAmountMismatch, Prefix: "TEST-MISMATCH", Description: "OCR amount differs from entered amount; requires manual review."},
}

// Handler serves vendor stub HTTP endpoints.
type Handler struct {
	stub *Stub
}

func NewHandler(stub *Stub) *Handler {
	return &Handler{stub: stub}
}

// HandleValidate handles POST /api/vendor/validate
func (h *Handler) HandleValidate(w http.ResponseWriter, r *http.Request) {
	// 50ms artificial latency to simulate real vendor round-trip
	time.Sleep(50 * time.Millisecond)

	if err := r.ParseMultipartForm(32 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_form", "Could not parse multipart form")
		return
	}

	accountID := r.FormValue("account_id")
	if accountID == "" {
		writeError(w, http.StatusUnprocessableEntity, "missing_account_id", "account_id is required")
		return
	}

	amountStr := r.FormValue("amount")
	amount, err := strconv.ParseInt(amountStr, 10, 64)
	if err != nil || amount <= 0 {
		writeError(w, http.StatusUnprocessableEntity, "invalid_amount", "amount must be a positive integer (cents)")
		return
	}

	frontImage := readFormFile(r, "front_image")
	backImage := readFormFile(r, "back_image")

	scenario := r.FormValue("scenario")
	if headerScenario := r.Header.Get("X-Vendor-Scenario"); headerScenario != "" {
		scenario = headerScenario
	}

	req := VendorRequest{
		AccountID:  accountID,
		Amount:     amount,
		FrontImage: frontImage,
		BackImage:  backImage,
		Scenario:   scenario,
	}

	slog.Info("vendor validate request",
		"account_id", accountID,
		"amount_cents", amount,
		"scenario_override", scenario,
	)

	resp, err := h.stub.Validate(r.Context(), req)
	if err != nil {
		slog.Error("vendor validate failed", "error", err)
		writeError(w, http.StatusInternalServerError, "vendor_error", "Vendor validation failed")
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(resp)
}

// HandleScenarios handles GET /api/vendor/scenarios
func (h *Handler) HandleScenarios(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(scenarioDescriptions)
}

func readFormFile(r *http.Request, field string) []byte {
	f, _, err := r.FormFile(field)
	if err != nil {
		return nil
	}
	defer f.Close()
	data, _ := io.ReadAll(f)
	return data
}

func writeError(w http.ResponseWriter, code int, errKey, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error":   errKey,
		"message": message,
	})
}
