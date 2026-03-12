# Decision Log
## Mobile Check Deposit System

This document records key architectural and technical decisions made during the build,
the alternatives considered, and the rationale for each choice.

---

## ADR-001: Modular Monolith vs. Microservices

**Decision:** Build as a modular monolith — one deployable binary with strict internal package boundaries.

**Context:**
The system has five natural service domains: vendor validation, funding/business rules, operator
review, settlement, and reversal. These could be separate microservices, but the project scope
and evaluation criteria prioritize demonstrating domain logic over infrastructure complexity.

**Alternatives Considered:**

| Option | Pros | Cons |
|---|---|---|
| Microservices (5 services) | Production-realistic, independent scaling | 60%+ time on infra, not domain logic; overkill for SQLite |
| Traditional monolith | Fast to build | Spaghetti deps; hard to reason about; no clear boundaries |
| **Modular monolith** ✅ | Clean boundaries, single deploy, extractable later | Shared process (acceptable for MVP) |

**Rationale:**
Each package (`internal/funding`, `internal/vendor`, etc.) exposes only an interface to its
consumers. Replacing an in-process call with an HTTP/gRPC call requires changing only the
interface implementation — not the business logic. This gives us microservice-ready design
with monolith simplicity.

**Future Migration Path:**
When the system needs to scale independently, extract packages in this order:
1. `vendor` — highest external latency, best candidate for independent scaling
2. `settlement` — batch job, natural async boundary
3. `funding` — core business logic, extract last

---

## ADR-002: Go (Golang) vs. Java

**Decision:** Go (Golang) with standard library + minimal dependencies.

**Context:**
The spec listed Go or Java as acceptable choices.

**Alternatives Considered:**

| Option | Pros | Cons |
|---|---|---|
| Java (Spring Boot) | Enterprise standard, rich ecosystem | Heavy framework magic; JVM startup overhead; verbose for this scope |
| **Go** ✅ | Fast compile, idiomatic for services, excellent stdlib, single binary output | Less enterprise tooling (acceptable for MVP) |

**Rationale:**
Go produces a single statically-linked binary that runs in a minimal Docker image.
The standard library covers HTTP, JSON, SQL, and concurrency without a framework.
The explicit error handling model (`if err != nil`) makes the business logic more
auditable — every failure path is visible, which matters for a compliance-adjacent system.

**Go version:** 1.22 (uses `log/slog` for structured logging, `net/http` improvements)

---

## ADR-003: SQLite vs. PostgreSQL

**Decision:** SQLite with `mattn/go-sqlite3`.

**Context:**
The spec explicitly permits a local data store. Settlement files are written to disk.
The system is single-instance for MVP.

**Alternatives Considered:**

| Option | Pros | Cons |
|---|---|---|
| PostgreSQL | Production-grade, concurrent writes, JSON operators | Requires separate container; connection pooling; overkill for demo |
| **SQLite** ✅ | Zero-config, file-based, full ACID compliance, great for single-instance | No concurrent multi-writer support |
| In-memory (map) | Fast for tests | No persistence; can't inspect state |

**Rationale:**
SQLite is ACID-compliant and sufficient for a single-server deployment. The schema uses
proper foreign keys, indexes, and constraints — the same patterns would work in PostgreSQL.
Migrating to PostgreSQL requires changing only the driver and connection string in `store/sqlite.go`.

**Test strategy:** Tests use `:memory:` SQLite databases — each test gets a fresh, isolated DB.

---

## ADR-004: Vendor Service Stub Design

**Decision:** Deterministic scenario routing via account number prefix OR `X-Vendor-Scenario` header.

**Context:**
The spec requires a configurable stub that returns differentiated responses without code changes.

**Alternatives Considered:**

| Option | Pros | Cons |
|---|---|---|
| Config file (YAML/JSON) | Easy to change | Requires file management; harder to use in automated tests |
| Random responses | Tests chaos scenarios | Non-deterministic; makes tests flaky |
| **Account prefix + header** ✅ | Deterministic, self-documenting, works in tests + manual demo | Requires documented prefix table |
| Separate stub service | True integration test | Network overhead; complicates single-command setup |

**Rationale:**
Account prefix routing (`TEST-BLUR-*`, `TEST-MICR-*`, etc.) makes test intent visible in
the test data itself. The `X-Vendor-Scenario` header allows overriding for one-off manual testing
without changing account numbers. The `VENDOR_DEFAULT_SCENARIO` env var sets the system default.

**Scenario routing priority:**
1. `X-Vendor-Scenario` request header (highest — for one-off manual tests)
2. Account number prefix (for automated tests and demos)
3. `VENDOR_DEFAULT_SCENARIO` env var (system default)
4. `CleanPass` (hardcoded fallback)

---

## ADR-005: Settlement File Format — JSON vs. Binary X9 ICL

**Decision:** X9-structured JSON (mirrors X9 ICL schema but serialized as JSON).

**Context:**
Real X9.37 ICL files are a fixed-width binary format requiring licensed parsing libraries.
The spec states "X9 ICL format or structured equivalent."

**Alternatives Considered:**

| Option | Pros | Cons |
|---|---|---|
| Real X9.37 binary | Production-accurate | Licensed library required; opaque binary; hard to inspect/test |
| **X9-structured JSON** ✅ | Human-readable, inspectable, correct record types and field names | Not a real X9 file (acceptable for MVP) |
| CSV | Simple | Loses X9 structural semantics |

**Rationale:**
The JSON output preserves all X9 record types (01 file header, 10 cash letter header, 20 bundle
header, 25 check detail, 70 bundle control, 90 cash letter control, 99 file control) and field
names. A production implementation would replace the JSON serializer with a binary X9 writer —
the data model does not change.

---

## ADR-006: Transfer State Machine Implementation

**Decision:** Explicit FSM struct with a `ValidTransitions` map and mandatory audit logging on every transition.

**Context:**
The spec defines 8 states and specific valid paths. Incorrect state transitions could result
in deposits being posted without validation, which is the core compliance risk.

**Alternatives Considered:**

| Option | Pros | Cons |
|---|---|---|
| Direct status updates in service code | Simple | No enforcement; easy to bypass; no audit |
| Enum + switch statement | Readable | No runtime enforcement of valid transitions |
| **FSM struct with ValidTransitions map** ✅ | Enforced at runtime; centralized; audited | Slightly more code |
| State machine library | Feature-rich | Dependency for something we can write in 50 lines |

**Rationale:**
Every status change in the system routes through `FSM.Transition()`. This function:
1. Validates the transition is in `ValidTransitions[currentStatus]`
2. Returns `ErrInvalidTransition` if not — callers cannot silently bypass this
3. Writes an `AuditLog` entry atomically with the status change
4. Is the ONLY place in the codebase that modifies transfer status

This makes the compliance story clear: "no transfer changes state without an audit log entry."

---

## ADR-007: Operator UI — Vanilla JS vs. React

**Decision:** Single-file vanilla HTML/JS/CSS served by the Go binary.

**Context:**
The spec requires a "minimal UI." The operator UI needs: review queue, approve/reject,
ledger view, settlement view, audit log.

**Alternatives Considered:**

| Option | Pros | Cons |
|---|---|---|
| React/Next.js | Rich ecosystem, component model | Build step; separate dev server; adds infra complexity |
| **Vanilla HTML/JS** ✅ | Zero build step; served directly by Go; one file | Less maintainable at scale (fine for MVP) |
| CLI only | Even simpler | Harder to show check images; less impressive for hiring demo |

**Rationale:**
The operator UI is a demo/evaluation artifact, not a production front-end. Vanilla JS with
the Fetch API covers all requirements. The Go server serves `web/operator/index.html` directly
at `GET /` — no separate web server needed. This keeps `docker compose up` truly one-command.

---

## ADR-008: Return Fee Hard-Coding

**Decision:** `RETURN_FEE = 3000` (cents = $30.00) hard-coded as a package-level constant.

**Context:**
The spec states "$30 hard-coded for MVP."

**Future consideration:**
Move to correspondent config so different correspondents can have different fee schedules.
The `CorrespondentConfig` struct already supports per-correspondent settings — add `ReturnFeecents int64`.

---

## Risks & Limitations

- **Not production-ready:** This system uses synthetic data, a stubbed vendor, and a simplified
  settlement format. It is a demonstration of architecture and domain logic patterns.

- **SQLite concurrency:** SQLite supports one writer at a time. Under concurrent load, write
  operations queue. Acceptable for a single-instance demo; use PostgreSQL for production.

- **No authentication:** The API has no auth layer. In production, all endpoints require
  authenticated sessions (operator UI requires role-based access control).

- **No real PII/check images:** Test fixtures use synthetic images. No real check data,
  account numbers, routing numbers, or personal information is used anywhere.

- **X9 file format:** The settlement file is X9-structured JSON, not a real X9.37 binary ICL file.
  A production integration requires a licensed X9 library and Settlement Bank connectivity.

- **EOD cutoff is server-local time:** The cutoff logic uses the server's clock. In production,
  this should be a configurable, audited process tied to the core banking system's calendar.

- **No regulatory claims:** This system does not claim compliance with Regulation CC, BSA/AML,
  NACHA, or any other regulatory framework. It demonstrates the architectural patterns that
  such a system would use.
