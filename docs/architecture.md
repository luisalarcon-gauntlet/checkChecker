# Architecture
## Mobile Check Deposit System

---

## System Overview

This system is a **modular monolith** — a single deployable Go binary organized into
independently-bounded internal packages. Each package owns its domain logic and exposes
only interface-based contracts to other packages.

---

## High-Level Architecture

```
┌─────────────────────────────────────────────────────────────────────────────┐
│                          Docker Container (Port 8080)                        │
│                                                                               │
│  ┌──────────────────────────────────────────────────────────────────────┐   │
│  │                        Go HTTP Server (chi router)                    │   │
│  │                                                                        │   │
│  │  ┌─────────────┐  ┌─────────────┐  ┌─────────────┐  ┌────────────┐  │   │
│  │  │  /api/      │  │  /api/      │  │  /api/      │  │  /api/     │  │   │
│  │  │  deposits   │  │  operator   │  │  settlement │  │  vendor    │  │   │
│  │  └──────┬──────┘  └──────┬──────┘  └──────┬──────┘  └─────┬──────┘  │   │
│  │         │                │                │               │          │   │
│  │  ┌──────▼──────┐  ┌──────▼──────┐  ┌──────▼──────┐  ┌────▼───────┐ │   │
│  │  │  Funding    │  │  Operator   │  │ Settlement  │  │  Vendor    │ │   │
│  │  │  Service   │  │  Service    │  │  Service    │  │  Stub      │ │   │
│  │  └──────┬──────┘  └──────┬──────┘  └──────┬──────┘  └────────────┘ │   │
│  │         │                │                │                          │   │
│  │         └────────────────┼────────────────┘                          │   │
│  │                          │                                            │   │
│  │  ┌───────────────────────▼──────────────────────────────────────┐   │   │
│  │  │                   State Machine (FSM)                          │   │   │
│  │  │   Requested→Validating→Analyzing→Approved→FundsPosted         │   │   │
│  │  │                       →Completed / Rejected / Returned         │   │   │
│  │  └───────────────────────┬──────────────────────────────────────┘   │   │
│  │                          │                                            │   │
│  │  ┌───────────────────────▼──────────────────────────────────────┐   │   │
│  │  │                   SQLite Store                                  │   │   │
│  │  │  transfers | ledger_entries | operator_actions | audit_log     │   │   │
│  │  │  settlement_batches | settlement_batch_transfers               │   │   │
│  │  └──────────────────────────────────────────────────────────────┘   │   │
│  └──────────────────────────────────────────────────────────────────────┘   │
│                                                                               │
│  ┌─────────────────────────────┐  ┌────────────────────────────────────┐    │
│  │  /app/data/deposits.db      │  │  /app/data/settlement/             │    │
│  │  (SQLite file on host vol.) │  │  YYYY-MM-DD.json (X9 batch files)  │    │
│  └─────────────────────────────┘  └────────────────────────────────────┘    │
└─────────────────────────────────────────────────────────────────────────────┘
                        │
                        │ http://localhost:8080
                        │
           ┌────────────▼────────────┐
           │  Operator Browser UI    │
           │  (Vanilla HTML/JS at /) │
           └─────────────────────────┘
```

---

## Package Boundaries & Dependency Graph

```
cmd/server/main.go
│
├── internal/vendor          (Vendor Service Stub — no dependencies on other packages)
│     ├── stub.go            Deterministic scenario routing
│     └── handler.go         POST /api/vendor/validate
│
├── internal/statemachine    (FSM — depends only on store interfaces)
│     └── fsm.go             Transition(), ValidTransitions map, audit on every change
│
├── internal/store           (Persistence layer — no business logic)
│     ├── models.go          All struct definitions
│     └── sqlite.go          CRUD implementations, auto-migration
│
├── internal/funding         (Core business logic)
│     ├── service.go         ProcessDeposit(), ApplyBusinessRules(), PostFunds()
│     └── handler.go         POST /api/deposits, GET /api/deposits/:id
│         └── depends on: vendor (interface), statemachine, store
│
├── internal/operator        (Review workflow)
│     ├── service.go         GetReviewQueue(), ApproveTransfer(), RejectTransfer()
│     └── handler.go         GET /api/operator/queue, POST approve/reject
│         └── depends on: funding (interface), statemachine, store
│
├── internal/settlement      (EOD batch generation)
│     ├── service.go         GenerateBatch(), GenerateX9File(), AcknowledgeBatch()
│     └── handler.go         POST /api/settlement/generate
│         └── depends on: statemachine, store
│
├── internal/reversal        (Return/reversal handling)
│     ├── service.go         ProcessReturn() — creates reversal + fee ledger entries
│     └── handler.go         POST /api/deposits/:id/simulate-return
│         └── depends on: statemachine, store
│
└── web/operator/index.html  (Single-file vanilla JS operator UI)
```

**Dependency rule:** Arrows only point DOWN and RIGHT. No circular dependencies.
`store` never imports `funding`. `vendor` never imports `operator`. Enforced by Go's
import cycle detection at compile time.

---

## Data Flow: Happy Path

```
Investor (mobile simulation)
        │
        │  POST /api/deposits
        │  multipart: account_id, amount, front_image, back_image
        ▼
┌─────────────────┐
│  Funding Handler │
└────────┬────────┘
         │ 1. Parse + validate request
         │ 2. Create Transfer (status=Requested)
         │ 3. FSM: Requested → Validating
         ▼
┌─────────────────┐
│  Vendor Stub    │  (in-process call, simulates external vendor API)
│  Validate()     │
└────────┬────────┘
         │  Returns VendorResponse:
         │  { IQAPassed: true, MICRConfidence: 0.98,
         │    AmountMatch: true, RequiresReview: false }
         ▼
┌─────────────────┐
│  Funding Service │
│  Business Rules  │
└────────┬────────┘
         │ 4. FSM: Validating → Analyzing
         │ 5. Check deposit limit ($5,000 max)
         │ 6. Check for duplicate deposits
         │ 7. No review required → FSM: Analyzing → Approved
         ▼
┌─────────────────┐
│  Funding Service │
│  PostFunds()    │
└────────┬────────┘
         │ 8. Create LedgerEntry (DEPOSIT):
         │    from: OmnibusAccount → to: InvestorAccount
         │ 9. FSM: Approved → FundsPosted
         ▼
┌─────────────────┐
│  Settlement     │
│  GenerateBatch()│  (triggered at EOD or manually)
└────────┬────────┘
         │ 10. Batch all FundsPosted transfers for processing date
         │ 11. Generate X9-structured JSON file
         │ 12. FSM: FundsPosted → Completed (for each transfer)
         ▼
    Settlement file written to /app/data/settlement/YYYY-MM-DD.json
```

---

## Data Flow: Operator Review Path (MICR Failure)

```
Investor submits check with TEST-MICR account prefix
        │
        ▼
Vendor Stub returns: { MICRConfidence: 0.2, RequiresReview: true }
        │
        ▼
Funding Service: FSM → Analyzing (stays here, surfaces to operator queue)
        │
        ▼
Operator UI: Review Queue shows transfer with:
  - Check images (front + back)
  - MICR data + confidence score (0.2 = LOW)
  - Risk indicators: ["micr_low_confidence"]
  - Entered amount vs. recognized amount
        │
        │  Operator clicks [Approve]
        │  Enters operator_id + notes
        ▼
Operator Service: ApproveTransfer()
  - FSM: Analyzing → Approved (logged with operator ID)
  - Calls funding.PostFunds() → FundsPosted
  - OperatorAction record created
  - AuditLog entry written
```

---

## Data Flow: Return / Reversal

```
Check bounced (NSF / insufficient funds at paying bank)
        │
        │  POST /api/deposits/:id/simulate-return
        │  { reason: "NSF - insufficient funds" }
        ▼
Reversal Service: ProcessReturn()
        │
        ├── Create LedgerEntry (REVERSAL):
        │   from: InvestorAccount → to: OmnibusAccount
        │   amount: original deposit amount
        │
        ├── Create LedgerEntry (RETURN_FEE):
        │   from: InvestorAccount → to: FEE-ACCOUNT
        │   amount: 3000 cents ($30.00)
        │
        ├── FSM: FundsPosted → Returned
        │
        └── "Notify investor" (logged stub — no real email in MVP)

Net effect on investor account:
  Original credit:  +$1,500.00
  Reversal debit:   -$1,500.00
  Return fee:       -$30.00
  Net:              -$30.00
```

---

## Transfer State Machine

```
                    ┌─────────────┐
                    │  Requested  │ ← investor submits check
                    └──────┬──────┘
                           │ FSM.Transition(Validating)
                    ┌──────▼──────┐
                    │  Validating │ ← vendor stub called
                    └──────┬──────┘
               ┌───────────┼───────────┐
         IQA   │           │           │ IQA pass,
         fail  │           │           │ needs review
               ▼           │           ▼
          ┌──────────┐     │     ┌───────────┐
          │ Rejected │     │     │ Analyzing │ ← operator queue
          └──────────┘     │     └─────┬─────┘
               ▲           │     ┌─────┴──────┐
               │     rules │     │            │
               │     pass  ▼     ▼ reject     ▼ approve
               │      ┌──────────┐       ┌──────────┐
               └──────│ Rejected │       │ Approved │
                      └──────────┘       └────┬─────┘
                                              │ PostFunds()
                                        ┌─────▼──────┐
                                        │ FundsPosted│ ← ledger entry created
                                        └─────┬──────┘
                                   ┌──────────┼──────────┐
                                   │          │           │
                              settle         │        bounced
                                   │          │           │
                             ┌─────▼────┐    │    ┌──────▼───┐
                             │Completed │    │    │ Returned │
                             └──────────┘    │    └──────────┘
                                             │
                                        (manual reject
                                         by operator
                                         post-approval)
```

---

## Database Schema

```sql
-- Core transfer record
transfers (
  id TEXT PRIMARY KEY,
  account_id TEXT NOT NULL,
  correspondent_id TEXT NOT NULL,
  omnibus_account_id TEXT NOT NULL,
  amount INTEGER NOT NULL,           -- cents
  status TEXT NOT NULL,
  vendor_transaction_id TEXT,
  micr_data TEXT,                    -- JSON blob
  vendor_score REAL,
  risk_indicators TEXT,              -- JSON array
  entered_amount INTEGER,
  recognized_amount INTEGER,
  front_image_path TEXT,
  back_image_path TEXT,
  submitted_at DATETIME NOT NULL,
  processing_date DATETIME NOT NULL,
  updated_at DATETIME NOT NULL,
  settlement_batch_id TEXT,
  return_fee INTEGER,
  notes TEXT
)

-- Double-entry ledger
ledger_entries (
  id TEXT PRIMARY KEY,
  transfer_id TEXT NOT NULL REFERENCES transfers(id),
  to_account_id TEXT NOT NULL,
  from_account_id TEXT NOT NULL,
  type TEXT NOT NULL DEFAULT 'MOVEMENT',
  memo TEXT NOT NULL DEFAULT 'FREE',
  sub_type TEXT NOT NULL,            -- DEPOSIT | REVERSAL | RETURN_FEE
  transfer_type TEXT NOT NULL DEFAULT 'CHECK',
  currency TEXT NOT NULL DEFAULT 'USD',
  amount INTEGER NOT NULL,           -- cents
  posted_at DATETIME NOT NULL,
  is_reversal INTEGER NOT NULL DEFAULT 0
)

-- Operator actions (approve/reject/override)
operator_actions (
  id TEXT PRIMARY KEY,
  transfer_id TEXT NOT NULL REFERENCES transfers(id),
  operator_id TEXT NOT NULL,
  action TEXT NOT NULL,              -- APPROVE | REJECT | OVERRIDE_CONTRIBUTION
  reason TEXT NOT NULL,
  previous_status TEXT NOT NULL,
  new_status TEXT NOT NULL,
  created_at DATETIME NOT NULL
)

-- Settlement batches
settlement_batches (
  id TEXT PRIMARY KEY,
  processing_date TEXT NOT NULL,     -- YYYY-MM-DD
  generated_at DATETIME NOT NULL,
  transfer_count INTEGER NOT NULL,
  total_amount INTEGER NOT NULL,     -- cents
  file_path TEXT NOT NULL,
  acknowledged_at DATETIME,
  status TEXT NOT NULL               -- PENDING | SUBMITTED | ACKNOWLEDGED
)

-- Audit log (append-only)
audit_log (
  id TEXT PRIMARY KEY,
  entity_type TEXT NOT NULL,
  entity_id TEXT NOT NULL,
  event TEXT NOT NULL,
  detail TEXT,                       -- JSON blob
  actor_id TEXT NOT NULL,
  created_at DATETIME NOT NULL
)
```

---

## API Reference Summary

| Method | Path | Description |
|--------|------|-------------|
| POST | /api/deposits | Submit check deposit |
| GET | /api/deposits | List deposits (filterable) |
| GET | /api/deposits/:id | Get deposit detail |
| POST | /api/deposits/:id/post-funds | Post funds to ledger |
| POST | /api/deposits/:id/simulate-return | Simulate bounced check |
| GET | /api/operator/queue | Get review queue |
| GET | /api/operator/transfers/:id | Get transfer detail |
| POST | /api/operator/transfers/:id/approve | Approve flagged deposit |
| POST | /api/operator/transfers/:id/reject | Reject flagged deposit |
| GET | /api/operator/audit-log/:id | Get audit trail for transfer |
| POST | /api/settlement/generate | Generate EOD settlement batch |
| GET | /api/settlement/batches | List settlement batches |
| GET | /api/settlement/batches/:id/file | Download X9 JSON file |
| POST | /api/settlement/batches/:id/acknowledge | Acknowledge settlement |
| GET | /api/vendor/scenarios | List stub scenarios |
| GET | /health | Health check |

---

## Technology Stack

| Layer | Choice | Rationale |
|---|---|---|
| Language | Go 1.22 | Single binary, fast compile, explicit error handling |
| HTTP Router | chi v5 | Lightweight, idiomatic, URL params without regex |
| Database | SQLite (go-sqlite3) | Zero-config, file-based, ACID, perfect for single-instance |
| UUID | google/uuid | RFC 4122 compliant IDs |
| Testing | testify/assert | Clean assertions without boilerplate |
| Config | godotenv | Twelve-factor app style env config |
| Logging | log/slog (stdlib) | Structured logging, no external dependency |
| Container | Docker (multi-stage) | Alpine runtime image, ~20MB final size |
