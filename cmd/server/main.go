package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yourusername/mobile-check-deposit/internal/funding"
	"github.com/yourusername/mobile-check-deposit/internal/operator"
	"github.com/yourusername/mobile-check-deposit/internal/reversal"
	"github.com/yourusername/mobile-check-deposit/internal/settlement"
	"github.com/yourusername/mobile-check-deposit/internal/statemachine"
	"github.com/yourusername/mobile-check-deposit/internal/store"
	"github.com/yourusername/mobile-check-deposit/internal/vendor"
)

func main() {
	loadDotEnv(".env")

	port := envOrDefault("PORT", "8080")
	dbPath := envOrDefault("DB_PATH", "./data/deposits.db")
	settlementDir := envOrDefault("SETTLEMENT_OUTPUT_DIR", "./data/settlement")
	configPath := envOrDefault("CONFIG_PATH", "./config/correspondents.json")
	vendorScenario := os.Getenv("VENDOR_DEFAULT_SCENARIO")

	// Ensure data directories exist before opening DB
	if err := os.MkdirAll(filepath.Dir(dbPath), 0755); err != nil {
		slog.Error("failed to create data directory", "error", err)
		os.Exit(1)
	}
	if err := os.MkdirAll(settlementDir, 0755); err != nil {
		slog.Error("failed to create settlement directory", "error", err)
		os.Exit(1)
	}

	// Init store
	db, err := store.NewSQLiteStore(dbPath)
	if err != nil {
		slog.Error("failed to open database", "db_path", dbPath, "error", err)
		os.Exit(1)
	}
	defer db.Close()

	// Load correspondent config
	corrConfig, err := funding.LoadCorrespondentConfig(configPath)
	if err != nil {
		slog.Error("failed to load correspondent config", "path", configPath, "error", err)
		os.Exit(1)
	}

	// Init services
	fsm := statemachine.New(db)
	vendorStub := vendor.NewStub(vendorScenario)
	fundingSvc := funding.NewFundingService(db, vendorStub, fsm, corrConfig)
	operatorSvc := operator.NewOperatorService(db, fsm, fundingSvc)
	settlementSvc := settlement.NewSettlementService(db, fsm, settlementDir)
	reversalSvc := reversal.NewReversalService(db, fsm)

	// Init handlers
	vendorHandler := vendor.NewHandler(vendorStub)
	fundingHandler := funding.NewHandler(fundingSvc, db)
	operatorHandler := operator.NewHandler(operatorSvc, db)
	settlementHandler := settlement.NewHandler(settlementSvc)
	reversalHandler := reversal.NewHandler(reversalSvc)

	// Router
	mux := http.NewServeMux()

	// Health check
	mux.HandleFunc("GET /health", handleHealth(db))

	// Operator UI — serve index.html at root
	mux.HandleFunc("GET /", serveOperatorUI)

	// Vendor endpoints
	mux.HandleFunc("POST /api/vendor/validate", vendorHandler.HandleValidate)
	mux.HandleFunc("GET /api/vendor/scenarios", vendorHandler.HandleScenarios)

	// Deposit endpoints
	mux.HandleFunc("POST /api/deposits", fundingHandler.HandleCreateDeposit)
	mux.HandleFunc("GET /api/deposits", fundingHandler.HandleListDeposits)
	mux.HandleFunc("GET /api/deposits/{id}", fundingHandler.HandleGetDeposit)
	mux.HandleFunc("POST /api/deposits/{id}/post-funds", fundingHandler.HandlePostFunds)
	mux.HandleFunc("POST /api/deposits/{id}/simulate-return", reversalHandler.HandleSimulateReturn)

	// Operator endpoints
	mux.HandleFunc("GET /api/operator/queue", operatorHandler.HandleGetQueue)
	mux.HandleFunc("GET /api/operator/transfers/{id}", operatorHandler.HandleGetTransfer)
	mux.HandleFunc("POST /api/operator/transfers/{id}/approve", operatorHandler.HandleApproveTransfer)
	mux.HandleFunc("POST /api/operator/transfers/{id}/reject", operatorHandler.HandleRejectTransfer)
	mux.HandleFunc("GET /api/operator/audit-log", operatorHandler.HandleListAuditLog)
	mux.HandleFunc("GET /api/operator/audit-log/{id}", operatorHandler.HandleGetAuditLogForTransfer)

	// Settlement endpoints
	mux.HandleFunc("POST /api/settlement/generate", settlementHandler.HandleGenerateBatch)
	mux.HandleFunc("GET /api/settlement/batches", settlementHandler.HandleListBatches)
	mux.HandleFunc("GET /api/settlement/batches/{id}", settlementHandler.HandleGetBatch)
	mux.HandleFunc("GET /api/settlement/batches/{id}/file", settlementHandler.HandleGetBatchFile)
	mux.HandleFunc("POST /api/settlement/batches/{id}/acknowledge", settlementHandler.HandleAcknowledgeBatch)

	// Apply middleware
	handler := withRequestLogger(withCORS(withRecoverer(mux)))

	slog.Info("Server started", "port", port, "db", dbPath)
	if err := http.ListenAndServe(":"+port, handler); err != nil {
		slog.Error("server failed", "error", err)
		os.Exit(1)
	}
}

// handleHealth returns a health check handler that pings the DB.
func handleHealth(db *store.SQLiteStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		dbStatus := "connected"
		// Quick connectivity check via the store
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if _, err := db.GetTransfer(ctx, "health-check-ping"); err != nil {
			// ErrTransferNotFound means DB is reachable; any other error is a problem
			if !errors.Is(err, store.ErrTransferNotFound) {
				dbStatus = "error"
			}
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"status": "ok",
			"time":   time.Now().UTC().Format(time.RFC3339),
			"db":     dbStatus,
		})
	}
}

// serveOperatorUI serves the operator web UI.
func serveOperatorUI(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	indexPath := filepath.Join("web", "operator", "index.html")
	http.ServeFile(w, r, indexPath)
}

// withCORS adds permissive CORS headers for local development.
func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// withRequestLogger logs method, path, status, and duration for every request.
func withRequestLogger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rw := &responseWriter{ResponseWriter: w, statusCode: http.StatusOK}
		next.ServeHTTP(rw, r)
		slog.Info("request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", rw.statusCode,
			"duration_ms", time.Since(start).Milliseconds(),
		)
	})
}

// withRecoverer catches panics and returns a 500.
func withRecoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				slog.Error("panic recovered", "panic", fmt.Sprintf("%v", rec))
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]string{
					"error":   "internal_error",
					"message": "An unexpected error occurred",
				})
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// responseWriter wraps http.ResponseWriter to capture the status code.
type responseWriter struct {
	http.ResponseWriter
	statusCode int
}

func (rw *responseWriter) WriteHeader(code int) {
	rw.statusCode = code
	rw.ResponseWriter.WriteHeader(code)
}

// loadDotEnv reads a .env file and sets unset environment variables.
// Non-fatal if the file doesn't exist — env vars may be set directly.
func loadDotEnv(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.TrimSpace(parts[0])
		val := strings.TrimSpace(parts[1])
		if os.Getenv(key) == "" {
			_ = os.Setenv(key, val)
		}
	}
}

// envOrDefault returns the env var value or the given default.
func envOrDefault(key, defaultVal string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return defaultVal
}
