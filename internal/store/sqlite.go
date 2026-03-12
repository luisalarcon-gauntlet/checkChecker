package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

var ErrTransferNotFound = errors.New("store: transfer not found")

// SQLiteStore is the concrete implementation backed by SQLite.
type SQLiteStore struct {
	db *sql.DB
}

// NewSQLiteStore opens (or creates) the SQLite database at dsn and runs migrations.
func NewSQLiteStore(dsn string) (*SQLiteStore, error) {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open db: %w", err)
	}

	if _, err := db.Exec(`PRAGMA journal_mode=WAL; PRAGMA foreign_keys=ON;`); err != nil {
		return nil, fmt.Errorf("store: set pragmas: %w", err)
	}

	s := &SQLiteStore{db: db}
	if err := s.migrate(); err != nil {
		return nil, fmt.Errorf("store: migrate: %w", err)
	}
	return s, nil
}

func (s *SQLiteStore) migrate() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS transfers (
	id                   TEXT PRIMARY KEY,
	account_id           TEXT NOT NULL,
	correspondent_id     TEXT NOT NULL,
	omnibus_account_id   TEXT NOT NULL DEFAULT '',
	amount               INTEGER NOT NULL DEFAULT 0,
	status               TEXT NOT NULL,
	vendor_transaction_id TEXT NOT NULL DEFAULT '',
	micr_data            TEXT NOT NULL DEFAULT '',
	vendor_score         REAL NOT NULL DEFAULT 0,
	risk_indicators      TEXT NOT NULL DEFAULT '',
	entered_amount       INTEGER NOT NULL DEFAULT 0,
	recognized_amount    INTEGER NOT NULL DEFAULT 0,
	front_image_path     TEXT NOT NULL DEFAULT '',
	back_image_path      TEXT NOT NULL DEFAULT '',
	submitted_at         TEXT NOT NULL,
	processing_date      TEXT NOT NULL,
	updated_at           TEXT NOT NULL,
	settlement_batch_id  TEXT NOT NULL DEFAULT '',
	return_fee           INTEGER NOT NULL DEFAULT 0,
	notes                TEXT NOT NULL DEFAULT '',
	requires_review      INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS ledger_entries (
	id              TEXT PRIMARY KEY,
	transfer_id     TEXT NOT NULL REFERENCES transfers(id),
	to_account_id   TEXT NOT NULL,
	from_account_id TEXT NOT NULL,
	type            TEXT NOT NULL,
	memo            TEXT NOT NULL DEFAULT '',
	sub_type        TEXT NOT NULL,
	transfer_type   TEXT NOT NULL DEFAULT 'CHECK',
	currency        TEXT NOT NULL DEFAULT 'USD',
	amount          INTEGER NOT NULL DEFAULT 0,
	posted_at       TEXT NOT NULL,
	is_reversal     INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS operator_actions (
	id              TEXT PRIMARY KEY,
	transfer_id     TEXT NOT NULL REFERENCES transfers(id),
	operator_id     TEXT NOT NULL,
	action          TEXT NOT NULL,
	reason          TEXT NOT NULL DEFAULT '',
	previous_status TEXT NOT NULL,
	new_status      TEXT NOT NULL,
	created_at      TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS settlement_batches (
	id              TEXT PRIMARY KEY,
	processing_date TEXT NOT NULL,
	generated_at    TEXT NOT NULL,
	transfer_count  INTEGER NOT NULL DEFAULT 0,
	total_amount    INTEGER NOT NULL DEFAULT 0,
	file_path       TEXT NOT NULL DEFAULT '',
	acknowledged_at TEXT,
	status          TEXT NOT NULL DEFAULT 'PENDING'
);

CREATE TABLE IF NOT EXISTS audit_logs (
	id          TEXT PRIMARY KEY,
	entity_type TEXT NOT NULL,
	entity_id   TEXT NOT NULL,
	event       TEXT NOT NULL,
	detail      TEXT NOT NULL DEFAULT '',
	actor_id    TEXT NOT NULL DEFAULT '',
	created_at  TEXT NOT NULL
);
`)
	return err
}

func (s *SQLiteStore) Close() error {
	return s.db.Close()
}

// ─── Transfer ────────────────────────────────────────────────────────────────

func (s *SQLiteStore) CreateTransfer(ctx context.Context, tr *Transfer) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO transfers (
	id, account_id, correspondent_id, omnibus_account_id, amount, status,
	vendor_transaction_id, micr_data, vendor_score, risk_indicators,
	entered_amount, recognized_amount, front_image_path, back_image_path,
	submitted_at, processing_date, updated_at, settlement_batch_id,
	return_fee, notes, requires_review
) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		tr.ID, tr.AccountID, tr.CorrespondentID, tr.OmnibusAccountID, tr.Amount, string(tr.Status),
		tr.VendorTransactionID, tr.MICRData, tr.VendorScore, tr.RiskIndicators,
		tr.EnteredAmount, tr.RecognizedAmount, tr.FrontImagePath, tr.BackImagePath,
		tr.SubmittedAt.UTC().Format(time.RFC3339Nano),
		tr.ProcessingDate.UTC().Format(time.RFC3339Nano),
		tr.UpdatedAt.UTC().Format(time.RFC3339Nano),
		tr.SettlementBatchID, tr.ReturnFee, tr.Notes, boolToInt(tr.RequiresReview),
	)
	if err != nil {
		return fmt.Errorf("store: create transfer: %w", err)
	}
	return nil
}

func (s *SQLiteStore) GetTransfer(ctx context.Context, id string) (*Transfer, error) {
	row := s.db.QueryRowContext(ctx, `SELECT
		id, account_id, correspondent_id, omnibus_account_id, amount, status,
		vendor_transaction_id, micr_data, vendor_score, risk_indicators,
		entered_amount, recognized_amount, front_image_path, back_image_path,
		submitted_at, processing_date, updated_at, settlement_batch_id,
		return_fee, notes, requires_review
	FROM transfers WHERE id = ?`, id)
	return scanTransfer(row)
}

func (s *SQLiteStore) UpdateTransferStatus(ctx context.Context, id string, status TransferStatus, updatedAt interface{}) error {
	var ts time.Time
	switch v := updatedAt.(type) {
	case time.Time:
		ts = v
	default:
		ts = time.Now().UTC()
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE transfers SET status = ?, updated_at = ? WHERE id = ?`,
		string(status), ts.UTC().Format(time.RFC3339Nano), id,
	)
	if err != nil {
		return fmt.Errorf("store: update transfer status: %w", err)
	}
	return nil
}

func (s *SQLiteStore) UpdateTransfer(ctx context.Context, tr *Transfer) error {
	_, err := s.db.ExecContext(ctx, `
UPDATE transfers SET
	account_id = ?, correspondent_id = ?, omnibus_account_id = ?, amount = ?,
	status = ?, vendor_transaction_id = ?, micr_data = ?, vendor_score = ?,
	risk_indicators = ?, entered_amount = ?, recognized_amount = ?,
	front_image_path = ?, back_image_path = ?, submitted_at = ?,
	processing_date = ?, updated_at = ?, settlement_batch_id = ?,
	return_fee = ?, notes = ?, requires_review = ?
WHERE id = ?`,
		tr.AccountID, tr.CorrespondentID, tr.OmnibusAccountID, tr.Amount,
		string(tr.Status), tr.VendorTransactionID, tr.MICRData, tr.VendorScore,
		tr.RiskIndicators, tr.EnteredAmount, tr.RecognizedAmount,
		tr.FrontImagePath, tr.BackImagePath,
		tr.SubmittedAt.UTC().Format(time.RFC3339Nano),
		tr.ProcessingDate.UTC().Format(time.RFC3339Nano),
		tr.UpdatedAt.UTC().Format(time.RFC3339Nano),
		tr.SettlementBatchID, tr.ReturnFee, tr.Notes, boolToInt(tr.RequiresReview),
		tr.ID,
	)
	if err != nil {
		return fmt.Errorf("store: update transfer: %w", err)
	}
	return nil
}

func (s *SQLiteStore) ListTransfers(ctx context.Context, f TransferFilters) ([]*Transfer, error) {
	query := `SELECT
		id, account_id, correspondent_id, omnibus_account_id, amount, status,
		vendor_transaction_id, micr_data, vendor_score, risk_indicators,
		entered_amount, recognized_amount, front_image_path, back_image_path,
		submitted_at, processing_date, updated_at, settlement_batch_id,
		return_fee, notes, requires_review
	FROM transfers WHERE 1=1`

	var args []interface{}

	if f.Status != "" {
		query += " AND status = ?"
		args = append(args, string(f.Status))
	}
	if f.AccountID != "" {
		query += " AND account_id = ?"
		args = append(args, f.AccountID)
	}
	if !f.DateFrom.IsZero() {
		query += " AND submitted_at >= ?"
		args = append(args, f.DateFrom.UTC().Format(time.RFC3339Nano))
	}
	if !f.DateTo.IsZero() {
		query += " AND submitted_at <= ?"
		args = append(args, f.DateTo.UTC().Format(time.RFC3339Nano))
	}
	if f.MinAmount > 0 {
		query += " AND amount >= ?"
		args = append(args, f.MinAmount)
	}
	if f.MaxAmount > 0 {
		query += " AND amount <= ?"
		args = append(args, f.MaxAmount)
	}
	query += " ORDER BY submitted_at DESC"
	if f.Limit > 0 {
		query += fmt.Sprintf(" LIMIT %d", f.Limit)
	}
	if f.Offset > 0 {
		query += fmt.Sprintf(" OFFSET %d", f.Offset)
	}

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list transfers: %w", err)
	}
	defer rows.Close()

	var results []*Transfer
	for rows.Next() {
		tr, err := scanTransferRow(rows)
		if err != nil {
			return nil, err
		}
		results = append(results, tr)
	}
	return results, rows.Err()
}

func (s *SQLiteStore) ListUnbatchedApprovedTransfers(ctx context.Context, processingDate string) ([]*Transfer, error) {
	// processingDate is YYYY-MM-DD; processing_date stored as RFC3339 so use LIKE
	rows, err := s.db.QueryContext(ctx, `SELECT
		id, account_id, correspondent_id, omnibus_account_id, amount, status,
		vendor_transaction_id, micr_data, vendor_score, risk_indicators,
		entered_amount, recognized_amount, front_image_path, back_image_path,
		submitted_at, processing_date, updated_at, settlement_batch_id,
		return_fee, notes, requires_review
	FROM transfers
	WHERE status = ?
	  AND (settlement_batch_id IS NULL OR settlement_batch_id = '')
	  AND processing_date LIKE ?`,
		string(StatusFundsPosted),
		processingDate+"%",
	)
	if err != nil {
		return nil, fmt.Errorf("store: list unbatched transfers: %w", err)
	}
	defer rows.Close()

	var results []*Transfer
	for rows.Next() {
		tr, err := scanTransferRow(rows)
		if err != nil {
			return nil, err
		}
		results = append(results, tr)
	}
	return results, rows.Err()
}

func (s *SQLiteStore) AddTransferToBatch(ctx context.Context, transferID, batchID string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE transfers SET settlement_batch_id = ?, updated_at = ? WHERE id = ?`,
		batchID, time.Now().UTC().Format(time.RFC3339Nano), transferID,
	)
	if err != nil {
		return fmt.Errorf("store: add transfer to batch: %w", err)
	}
	return nil
}

// ─── Ledger ───────────────────────────────────────────────────────────────────

func (s *SQLiteStore) CreateLedgerEntry(ctx context.Context, e *LedgerEntry) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO ledger_entries (
	id, transfer_id, to_account_id, from_account_id, type, memo,
	sub_type, transfer_type, currency, amount, posted_at, is_reversal
) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		e.ID, e.TransferID, e.ToAccountID, e.FromAccountID, e.Type, e.Memo,
		e.SubType, e.TransferType, e.Currency, e.Amount,
		e.PostedAt.UTC().Format(time.RFC3339Nano), boolToInt(e.IsReversal),
	)
	if err != nil {
		return fmt.Errorf("store: create ledger entry: %w", err)
	}
	return nil
}

func (s *SQLiteStore) GetLedgerEntriesForTransfer(ctx context.Context, transferID string) ([]*LedgerEntry, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT
		id, transfer_id, to_account_id, from_account_id, type, memo,
		sub_type, transfer_type, currency, amount, posted_at, is_reversal
	FROM ledger_entries WHERE transfer_id = ? ORDER BY posted_at ASC`, transferID)
	if err != nil {
		return nil, fmt.Errorf("store: get ledger entries: %w", err)
	}
	defer rows.Close()

	var results []*LedgerEntry
	for rows.Next() {
		var e LedgerEntry
		var postedAt string
		var isReversal int
		if err := rows.Scan(
			&e.ID, &e.TransferID, &e.ToAccountID, &e.FromAccountID, &e.Type, &e.Memo,
			&e.SubType, &e.TransferType, &e.Currency, &e.Amount, &postedAt, &isReversal,
		); err != nil {
			return nil, fmt.Errorf("store: scan ledger entry: %w", err)
		}
		e.PostedAt = parseTime(postedAt)
		e.IsReversal = isReversal != 0
		results = append(results, &e)
	}
	return results, rows.Err()
}

func (s *SQLiteStore) GetAccountBalance(ctx context.Context, accountID string) (int64, error) {
	row := s.db.QueryRowContext(ctx, `
SELECT
	COALESCE(SUM(CASE WHEN to_account_id = ? AND is_reversal = 0 THEN amount ELSE 0 END), 0)
	- COALESCE(SUM(CASE WHEN from_account_id = ? AND is_reversal = 0 THEN amount ELSE 0 END), 0)
FROM ledger_entries`, accountID, accountID)

	var balance int64
	if err := row.Scan(&balance); err != nil {
		return 0, fmt.Errorf("store: get account balance: %w", err)
	}
	return balance, nil
}

// ─── Operator Actions ─────────────────────────────────────────────────────────

func (s *SQLiteStore) CreateOperatorAction(ctx context.Context, a *OperatorAction) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO operator_actions (
	id, transfer_id, operator_id, action, reason, previous_status, new_status, created_at
) VALUES (?,?,?,?,?,?,?,?)`,
		a.ID, a.TransferID, a.OperatorID, a.Action, a.Reason,
		string(a.PreviousStatus), string(a.NewStatus),
		a.CreatedAt.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return fmt.Errorf("store: create operator action: %w", err)
	}
	return nil
}

func (s *SQLiteStore) ListOperatorActions(ctx context.Context, transferID string) ([]*OperatorAction, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT
		id, transfer_id, operator_id, action, reason, previous_status, new_status, created_at
	FROM operator_actions WHERE transfer_id = ? ORDER BY created_at ASC`, transferID)
	if err != nil {
		return nil, fmt.Errorf("store: list operator actions: %w", err)
	}
	defer rows.Close()

	var results []*OperatorAction
	for rows.Next() {
		var a OperatorAction
		var prevStatus, newStatus, createdAt string
		if err := rows.Scan(
			&a.ID, &a.TransferID, &a.OperatorID, &a.Action, &a.Reason,
			&prevStatus, &newStatus, &createdAt,
		); err != nil {
			return nil, fmt.Errorf("store: scan operator action: %w", err)
		}
		a.PreviousStatus = TransferStatus(prevStatus)
		a.NewStatus = TransferStatus(newStatus)
		a.CreatedAt = parseTime(createdAt)
		results = append(results, &a)
	}
	return results, rows.Err()
}

// ─── Settlement Batch ─────────────────────────────────────────────────────────

func (s *SQLiteStore) CreateSettlementBatch(ctx context.Context, b *SettlementBatch) error {
	var ackedAt interface{}
	if b.AcknowledgedAt != nil {
		ackedAt = b.AcknowledgedAt.UTC().Format(time.RFC3339Nano)
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO settlement_batches (
	id, processing_date, generated_at, transfer_count, total_amount, file_path, acknowledged_at, status
) VALUES (?,?,?,?,?,?,?,?)`,
		b.ID, b.ProcessingDate,
		b.GeneratedAt.UTC().Format(time.RFC3339Nano),
		b.TransferCount, b.TotalAmount, b.FilePath, ackedAt, b.Status,
	)
	if err != nil {
		return fmt.Errorf("store: create settlement batch: %w", err)
	}
	return nil
}

func (s *SQLiteStore) GetSettlementBatch(ctx context.Context, id string) (*SettlementBatch, error) {
	row := s.db.QueryRowContext(ctx, `SELECT
		id, processing_date, generated_at, transfer_count, total_amount, file_path, acknowledged_at, status
	FROM settlement_batches WHERE id = ?`, id)

	var b SettlementBatch
	var generatedAt string
	var ackedAt sql.NullString
	if err := row.Scan(
		&b.ID, &b.ProcessingDate, &generatedAt, &b.TransferCount,
		&b.TotalAmount, &b.FilePath, &ackedAt, &b.Status,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("store: settlement batch not found: %s", id)
		}
		return nil, fmt.Errorf("store: get settlement batch: %w", err)
	}
	b.GeneratedAt = parseTime(generatedAt)
	if ackedAt.Valid {
		t := parseTime(ackedAt.String)
		b.AcknowledgedAt = &t
	}
	return &b, nil
}

func (s *SQLiteStore) UpdateSettlementBatch(ctx context.Context, b *SettlementBatch) error {
	var ackedAt interface{}
	if b.AcknowledgedAt != nil {
		ackedAt = b.AcknowledgedAt.UTC().Format(time.RFC3339Nano)
	}
	_, err := s.db.ExecContext(ctx, `
UPDATE settlement_batches SET
	processing_date = ?, generated_at = ?, transfer_count = ?,
	total_amount = ?, file_path = ?, acknowledged_at = ?, status = ?
WHERE id = ?`,
		b.ProcessingDate,
		b.GeneratedAt.UTC().Format(time.RFC3339Nano),
		b.TransferCount, b.TotalAmount, b.FilePath, ackedAt, b.Status,
		b.ID,
	)
	if err != nil {
		return fmt.Errorf("store: update settlement batch: %w", err)
	}
	return nil
}

func (s *SQLiteStore) ListSettlementBatches(ctx context.Context) ([]*SettlementBatch, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT
		id, processing_date, generated_at, transfer_count, total_amount, file_path, acknowledged_at, status
	FROM settlement_batches ORDER BY generated_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("store: list settlement batches: %w", err)
	}
	defer rows.Close()

	var results []*SettlementBatch
	for rows.Next() {
		var b SettlementBatch
		var generatedAt string
		var ackedAt sql.NullString
		if err := rows.Scan(
			&b.ID, &b.ProcessingDate, &generatedAt, &b.TransferCount,
			&b.TotalAmount, &b.FilePath, &ackedAt, &b.Status,
		); err != nil {
			return nil, fmt.Errorf("store: scan settlement batch: %w", err)
		}
		b.GeneratedAt = parseTime(generatedAt)
		if ackedAt.Valid {
			t := parseTime(ackedAt.String)
			b.AcknowledgedAt = &t
		}
		results = append(results, &b)
	}
	return results, rows.Err()
}

func (s *SQLiteStore) GetTransfersByBatchID(ctx context.Context, batchID string) ([]*Transfer, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT
		id, account_id, correspondent_id, omnibus_account_id, amount, status,
		vendor_transaction_id, micr_data, vendor_score, risk_indicators,
		entered_amount, recognized_amount, front_image_path, back_image_path,
		submitted_at, processing_date, updated_at, settlement_batch_id,
		return_fee, notes, requires_review
	FROM transfers WHERE settlement_batch_id = ? ORDER BY submitted_at ASC`, batchID)
	if err != nil {
		return nil, fmt.Errorf("store: get transfers by batch: %w", err)
	}
	defer rows.Close()

	var results []*Transfer
	for rows.Next() {
		tr, err := scanTransferRow(rows)
		if err != nil {
			return nil, err
		}
		results = append(results, tr)
	}
	return results, rows.Err()
}

// ─── Audit Log ────────────────────────────────────────────────────────────────

func (s *SQLiteStore) CreateAuditLog(ctx context.Context, entry AuditLog) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO audit_logs (id, entity_type, entity_id, event, detail, actor_id, created_at)
VALUES (?,?,?,?,?,?,?)`,
		entry.ID, entry.EntityType, entry.EntityID, entry.Event,
		entry.Detail, entry.ActorID,
		entry.CreatedAt.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return fmt.Errorf("store: create audit log: %w", err)
	}
	return nil
}

func (s *SQLiteStore) ListAuditLogs(ctx context.Context, entityType, entityID string) ([]*AuditLog, error) {
	query := `SELECT id, entity_type, entity_id, event, detail, actor_id, created_at FROM audit_logs WHERE 1=1`
	var args []interface{}
	if entityType != "" {
		query += ` AND entity_type = ?`
		args = append(args, entityType)
	}
	if entityID != "" {
		query += ` AND entity_id = ?`
		args = append(args, entityID)
	}
	query += ` ORDER BY created_at ASC`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list audit logs: %w", err)
	}
	defer rows.Close()

	var results []*AuditLog
	for rows.Next() {
		var a AuditLog
		var createdAt string
		if err := rows.Scan(
			&a.ID, &a.EntityType, &a.EntityID, &a.Event, &a.Detail, &a.ActorID, &createdAt,
		); err != nil {
			return nil, fmt.Errorf("store: scan audit log: %w", err)
		}
		a.CreatedAt = parseTime(createdAt)
		results = append(results, &a)
	}
	return results, rows.Err()
}

// ─── Helpers ──────────────────────────────────────────────────────────────────

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func parseTime(s string) time.Time {
	s = strings.TrimSpace(s)
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05Z"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

type rowScanner interface {
	Scan(dest ...interface{}) error
}

func scanTransfer(row rowScanner) (*Transfer, error) {
	var tr Transfer
	var status, submittedAt, processingDate, updatedAt string
	var requiresReview int
	err := row.Scan(
		&tr.ID, &tr.AccountID, &tr.CorrespondentID, &tr.OmnibusAccountID, &tr.Amount, &status,
		&tr.VendorTransactionID, &tr.MICRData, &tr.VendorScore, &tr.RiskIndicators,
		&tr.EnteredAmount, &tr.RecognizedAmount, &tr.FrontImagePath, &tr.BackImagePath,
		&submittedAt, &processingDate, &updatedAt,
		&tr.SettlementBatchID, &tr.ReturnFee, &tr.Notes, &requiresReview,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrTransferNotFound
		}
		return nil, fmt.Errorf("store: scan transfer: %w", err)
	}
	tr.Status = TransferStatus(status)
	tr.SubmittedAt = parseTime(submittedAt)
	tr.ProcessingDate = parseTime(processingDate)
	tr.UpdatedAt = parseTime(updatedAt)
	tr.RequiresReview = requiresReview != 0
	return &tr, nil
}

func scanTransferRow(rows *sql.Rows) (*Transfer, error) {
	var tr Transfer
	var status, submittedAt, processingDate, updatedAt string
	var requiresReview int
	err := rows.Scan(
		&tr.ID, &tr.AccountID, &tr.CorrespondentID, &tr.OmnibusAccountID, &tr.Amount, &status,
		&tr.VendorTransactionID, &tr.MICRData, &tr.VendorScore, &tr.RiskIndicators,
		&tr.EnteredAmount, &tr.RecognizedAmount, &tr.FrontImagePath, &tr.BackImagePath,
		&submittedAt, &processingDate, &updatedAt,
		&tr.SettlementBatchID, &tr.ReturnFee, &tr.Notes, &requiresReview,
	)
	if err != nil {
		return nil, fmt.Errorf("store: scan transfer row: %w", err)
	}
	tr.Status = TransferStatus(status)
	tr.SubmittedAt = parseTime(submittedAt)
	tr.ProcessingDate = parseTime(processingDate)
	tr.UpdatedAt = parseTime(updatedAt)
	tr.RequiresReview = requiresReview != 0
	return &tr, nil
}
