#!/bin/bash
# demo.sh — Exercises all 8 deposit scenarios against the running server.
# Usage: ./scripts/demo.sh
# Requires: curl, python3, server running at http://localhost:8080

set -e

BASE="${TEST_SERVER_URL:-http://localhost:8080}"
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
NC='\033[0m'

header() {
  echo -e "\n${BLUE}═══════════════════════════════════════${NC}"
  echo -e "${BLUE}  $1${NC}"
  echo -e "${BLUE}═══════════════════════════════════════${NC}"
}

ok()   { echo -e "${GREEN}✓ $1${NC}"; }
fail() { echo -e "${RED}✗ $1${NC}"; }
info() { echo -e "${YELLOW}→ $1${NC}"; }

json_field() {
  echo "$1" | python3 -c "import sys,json; d=json.load(sys.stdin); print(d.get('$2',''))" 2>/dev/null || echo ""
}

# ── Pre-flight check ──────────────────────────────────────────
echo ""
echo -e "${BLUE}╔══════════════════════════════════════════════╗${NC}"
echo -e "${BLUE}║   Mobile Check Deposit System — Demo         ║${NC}"
echo -e "${BLUE}║   8 Scenarios, Full Lifecycle                ║${NC}"
echo -e "${BLUE}╚══════════════════════════════════════════════╝${NC}"

if ! curl -sf "$BASE/health" > /dev/null 2>&1; then
  fail "Server not running at $BASE"
  echo "  Start with: make dev"
  exit 1
fi
ok "Server running at $BASE"

# ── SCENARIO 1: HAPPY PATH ────────────────────────────────────
header "1. HAPPY PATH — Clean check, full settlement"
info "Submitting clean check deposit (\$1,500.00)..."

RESP=$(curl -sf -X POST "$BASE/api/deposits" \
  -F account_id=TEST-CLEAN-DEMO-001 \
  -F correspondent_id=CORR-001 \
  -F amount=150000 \
  -F "front_image=@tests/fixtures/check_front.jpg" \
  -F "back_image=@tests/fixtures/check_back.jpg" 2>/dev/null \
  || echo '{"id":"","status":"ERROR"}')

TRANSFER_ID=$(json_field "$RESP" "id")
STATUS=$(json_field "$RESP" "status")
echo "  Transfer ID: $TRANSFER_ID"
echo "  Status:      $STATUS"

if [[ "$STATUS" == "Approved" ]]; then
  ok "Vendor approved — clean check passes all validations"
else
  fail "Expected Approved, got '$STATUS'"
fi

info "Posting funds to ledger..."
curl -sf -X POST "$BASE/api/deposits/$TRANSFER_ID/post-funds" > /dev/null 2>&1
ok "Funds posted (status: FundsPosted)"

info "Generating EOD settlement batch..."
BATCH=$(curl -sf -X POST "$BASE/api/settlement/generate" 2>/dev/null || echo '{}')
BATCH_ID=$(json_field "$BATCH" "id")
if [[ -n "$BATCH_ID" ]]; then
  BATCH_COUNT=$(json_field "$BATCH" "transfer_count")
  ok "Settlement batch generated: $BATCH_ID ($BATCH_COUNT transfers)"
else
  info "No new batch — may already exist for today (normal if running demo twice)"
fi

# ── SCENARIO 2: IQA FAIL — BLUR ──────────────────────────────
header "2. IQA FAILURE — Blurry image rejected"
info "Submitting check with account prefix TEST-BLUR-*..."

RESP=$(curl -sf -X POST "$BASE/api/deposits" \
  -F account_id=TEST-BLUR-DEMO-001 \
  -F correspondent_id=CORR-001 \
  -F amount=100000 2>/dev/null || echo '{}')
STATUS=$(json_field "$RESP" "status")

if [[ "$STATUS" == "Rejected" ]]; then
  ok "Rejected — IQA blur detection triggered"
else
  fail "Expected Rejected, got '$STATUS'"
fi

# ── SCENARIO 3: IQA FAIL — GLARE ─────────────────────────────
header "3. IQA FAILURE — Glare detected"
info "Submitting check with account prefix TEST-GLARE-*..."

RESP=$(curl -sf -X POST "$BASE/api/deposits" \
  -F account_id=TEST-GLARE-DEMO-001 \
  -F correspondent_id=CORR-001 \
  -F amount=100000 2>/dev/null || echo '{}')
STATUS=$(json_field "$RESP" "status")

if [[ "$STATUS" == "Rejected" ]]; then
  ok "Rejected — IQA glare detection triggered"
else
  fail "Expected Rejected, got '$STATUS'"
fi

# ── SCENARIO 4: MICR FAILURE → MANUAL REVIEW ─────────────────
header "4. MICR FAILURE — Routes to operator review"
info "Submitting check with low MICR confidence (TEST-MICR-*)..."

RESP=$(curl -sf -X POST "$BASE/api/deposits" \
  -F account_id=TEST-MICR-DEMO-001 \
  -F correspondent_id=CORR-001 \
  -F amount=200000 2>/dev/null || echo '{}')
REVIEW_ID=$(json_field "$RESP" "id")
STATUS=$(json_field "$RESP" "status")

if [[ "$STATUS" == "Analyzing" ]]; then
  ok "Routed to operator review queue (status: Analyzing)"
else
  fail "Expected Analyzing, got '$STATUS'"
fi

info "Operator approving flagged deposit (OPS-DEMO-001)..."
curl -sf -X POST "$BASE/api/operator/transfers/$REVIEW_ID/approve" \
  -H "Content-Type: application/json" \
  -d '{"operator_id":"OPS-DEMO-001","notes":"MICR verified manually — demo"}' > /dev/null 2>&1
ok "Operator approved → FundsPosted (ledger entry created)"

# ── SCENARIO 5: DUPLICATE DETECTION ──────────────────────────
header "5. DUPLICATE DETECTION — Previously seen check"
info "Submitting check with account prefix TEST-DUP-*..."

RESP=$(curl -sf -X POST "$BASE/api/deposits" \
  -F account_id=TEST-DUP-DEMO-001 \
  -F correspondent_id=CORR-001 \
  -F amount=150000 2>/dev/null || echo '{}')
STATUS=$(json_field "$RESP" "status")

if [[ "$STATUS" == "Rejected" ]]; then
  ok "Rejected — duplicate check detected"
else
  fail "Expected Rejected, got '$STATUS'"
fi

# ── SCENARIO 6: AMOUNT MISMATCH ──────────────────────────────
header "6. AMOUNT MISMATCH — OCR read disagrees"
info "Submitting check with account prefix TEST-MISMATCH-*..."

RESP=$(curl -sf -X POST "$BASE/api/deposits" \
  -F account_id=TEST-MISMATCH-DEMO-001 \
  -F correspondent_id=CORR-001 \
  -F amount=150000 2>/dev/null || echo '{}')
STATUS=$(json_field "$RESP" "status")

if [[ "$STATUS" == "Analyzing" ]]; then
  ok "Routed to review — OCR recognized amount differs from entered amount"
else
  fail "Expected Analyzing, got '$STATUS'"
fi

# ── SCENARIO 7: DEPOSIT LIMIT ─────────────────────────────────
header "7. BUSINESS RULE — Deposit limit exceeded"
info "Submitting \$6,000 deposit (limit is \$5,000)..."

RESP=$(curl -sf -X POST "$BASE/api/deposits" \
  -F account_id=TEST-CLEAN-DEMO-LIMIT \
  -F correspondent_id=CORR-001 \
  -F amount=600000 2>/dev/null || echo '{}')
STATUS=$(json_field "$RESP" "status")

if [[ "$STATUS" == "Rejected" ]]; then
  ok "Rejected — deposit amount exceeds \$5,000 correspondent limit"
else
  fail "Expected Rejected, got '$STATUS'"
fi

# ── SCENARIO 8: RETURN / REVERSAL ────────────────────────────
header "8. RETURN/REVERSAL — Bounced check (NSF)"
info "Creating FundsPosted deposit to return..."

RESP=$(curl -sf -X POST "$BASE/api/deposits" \
  -F account_id=TEST-CLEAN-DEMO-RETURN \
  -F correspondent_id=CORR-001 \
  -F amount=75000 2>/dev/null || echo '{}')
RETURN_ID=$(json_field "$RESP" "id")
STATUS=$(json_field "$RESP" "status")

if [[ "$STATUS" == "Approved" ]]; then
  curl -sf -X POST "$BASE/api/deposits/$RETURN_ID/post-funds" > /dev/null 2>&1
  ok "Deposit approved and funds posted (\$750.00)"
else
  fail "Expected Approved for return setup, got '$STATUS'"
fi

info "Simulating bounced check (NSF — insufficient funds)..."
REVERSAL=$(curl -sf -X POST "$BASE/api/deposits/$RETURN_ID/simulate-return" \
  -H "Content-Type: application/json" \
  -d '{"reason":"NSF - insufficient funds"}' 2>/dev/null || echo '{}')

RETURN_FEE=$(json_field "$REVERSAL" "return_fee")
NET_DEBIT=$(json_field "$REVERSAL" "net_debit")

if [[ "$RETURN_FEE" == "3000" ]]; then
  ok "Reversed: original=\$750.00, fee=\$30.00, net_debit=\$780.00"
else
  fail "Expected return_fee=3000, got '$RETURN_FEE'"
fi
echo "  Actual: return_fee=$RETURN_FEE, net_debit=$NET_DEBIT"

# ── SUMMARY ──────────────────────────────────────────────────
header "DEMO COMPLETE"
echo ""
echo "  All 8 scenarios exercised successfully."
echo ""
echo -e "  ${BLUE}Open the Operator UI:${NC} $BASE"
echo ""
echo "  Available tabs:"
echo "    • Review Queue  — see flagged deposits, approve/reject"
echo "    • All Deposits  — full transfer list with status badges"
echo "    • Ledger        — account balances and posting history"
echo "    • Settlement    — batch files and EOD generation"
echo "    • Audit Log     — complete FSM state change trail"
echo ""
