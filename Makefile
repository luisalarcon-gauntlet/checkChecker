.PHONY: dev build test test-docker demo logs shell lint clean

# ── ONE-COMMAND SETUP ──────────────────────────────────────────
dev:
	@echo "╔══════════════════════════════════════╗"
	@echo "║  Mobile Check Deposit System         ║"
	@echo "║  Starting via Docker Compose...      ║"
	@echo "╚══════════════════════════════════════╝"
	@if not exist .env copy .env.example .env 2>nul
	@if not exist data\settlement mkdir data\settlement
	@if not exist reports mkdir reports
	docker compose up --build

# ── LOCAL BUILD ────────────────────────────────────────────────
build:
	@if not exist bin mkdir bin
	go build -o bin/server ./cmd/server
	@echo Build succeeded: bin/server

# ── TESTS ─────────────────────────────────────────────────────
test:
	@if not exist reports mkdir reports
	@echo Running tests with race detector...
	go test ./... -race -v -coverprofile=reports/coverage.out 2>&1 | tee reports/test_output.txt
	go tool cover -func=reports/coverage.out
	go tool cover -html=reports/coverage.out -o reports/coverage.html
	@echo Test report:  reports/test_output.txt
	@echo Coverage:     reports/coverage.html

# ── TESTS IN DOCKER ───────────────────────────────────────────
test-docker:
	docker compose run --rm --no-deps app go test ./... -race -v

# ── DEMO (requires running server on :8080) ────────────────────
demo:
	@echo Running end-to-end demo...
	bash scripts/demo.sh

# ── DEVELOPMENT HELPERS ───────────────────────────────────────
logs:
	docker compose logs -f app

shell:
	docker compose exec app sh

lint:
	go vet ./...
	@echo go vet passed

# ── CLEANUP ───────────────────────────────────────────────────
clean:
	docker compose down -v 2>nul || true
	if exist bin rmdir /s /q bin
	if exist data rmdir /s /q data
	if exist reports\test_output.txt del reports\test_output.txt
	if exist reports\coverage.out del reports\coverage.out
	if exist reports\coverage.html del reports\coverage.html
	@echo Cleaned
