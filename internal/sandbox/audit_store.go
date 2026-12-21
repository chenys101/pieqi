package sandbox

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"pieqi/internal/model"

	"github.com/google/uuid"
	"go.uber.org/zap"
	_ "modernc.org/sqlite"
)

const (
	AuditDBFileName   = "sandbox_audit.db"
	AuditLockFileName = "sandbox_audit.lock"

	AuditDefaultRetentionDays = 90
	AuditDefaultQueueSize     = 256
	AuditDefaultBusyTimeout   = 5 * time.Second
	AuditDefaultMaxWALBytes   = 4 << 20
	AuditDefaultQueryLimit    = 100
	AuditMaxQueryLimit        = 1000

	AuditCodeWriteFailed      = "audit_write_failed"
	AuditCodeInvalidRecord    = "audit_invalid_record"
	AuditCodeDuplicateEventID = "audit_duplicate_event_id"
	AuditCodeStoreLocked      = "audit_store_locked"
	AuditCodeStoreClosed      = "audit_store_closed"
	AuditCodeQueueFull        = "audit_queue_full"
	AuditCodeQueryFailed      = "audit_query_failed"
	AuditCodeCleanupFailed    = "audit_cleanup_failed"
	AuditCodeExportFailed     = "audit_export_failed"
	AuditCodeSchemaFailed     = "audit_schema_failed"
)

var (
	ErrAuditStoreLocked = errors.New("sandbox audit store: already locked by another writer")
	ErrAuditStoreClosed = errors.New("sandbox audit store: closed")
	ErrAuditQueueFull   = errors.New("sandbox audit queue full")
)

type AuditError struct {
	Code      string `json:"code"`
	EventType string `json:"event_type,omitempty"`
	Seq       int64  `json:"seq,omitempty"`
	Detail    string `json:"detail,omitempty"`
	Err       error  `json:"-"`
}

func (e *AuditError) Error() string {
	if e == nil {
		return ""
	}
	msg := "sandbox audit " + e.Code
	if e.EventType != "" {
		msg += " event_type=" + e.EventType
	}
	if e.Seq > 0 {
		msg += " seq=" + strconv.FormatInt(e.Seq, 10)
	}
	if e.Detail != "" {
		msg += ": " + RedactAuditString(e.Detail)
	}
	if e.Err != nil {
		msg += ": " + RedactAuditString(e.Err.Error())
	}
	return msg
}

func (e *AuditError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func AuditErrorCode(err error) string {
	var ae *AuditError
	if errors.As(err, &ae) {
		return ae.Code
	}
	return ""
}

type AuditStoreOptions struct {
	Dir         string
	QueueSize   int
	Logger      *zap.Logger
	BusyTimeout time.Duration
	MaxWALBytes int64
}

type AuditHealth struct {
	Dropped       int64  `json:"dropped"`
	WriteFailures int64  `json:"write_failures"`
	QueueLen      int    `json:"queue_len"`
	QueueCap      int    `json:"queue_cap"`
	Degraded      bool   `json:"degraded"`
	LastError     string `json:"last_error,omitempty"`
	LastFailureAt string `json:"last_failure_at,omitempty"`
	LastDropAt    string `json:"last_drop_at,omitempty"`
	Closed        bool   `json:"closed"`
}

type AuditStore struct {
	mu       sync.Mutex
	db       *sql.DB
	dir      string
	dbPath   string
	lockPath string
	lockFile *os.File
	logger   *zap.Logger

	qMu        sync.Mutex
	queue      chan AuditRecord
	workerDone chan struct{}
	closeDone  chan struct{}
	closing    atomic.Bool
	closed     bool
	closedFlag atomic.Bool

	busyTimeout time.Duration
	maxWALBytes int64
	appendCount int64

	writeHook func(op string) error

	dropped       atomic.Int64
	healthMu      sync.Mutex
	writeFailures int64
	degraded      bool
	lastError     string
	lastFailureAt string
	lastDropAt    string
}

var (
	_ AuditSink      = (*AuditStore)(nil)
	_ AsyncAuditSink = (*AuditStore)(nil)
)

func OpenAuditStore(opts AuditStoreOptions) (*AuditStore, error) {
	dir := strings.TrimSpace(opts.Dir)
	if dir == "" {
		return nil, &AuditError{Code: AuditCodeInvalidRecord, Detail: "audit dir required"}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, &AuditError{Code: AuditCodeSchemaFailed, Detail: "mkdir audit dir", Err: err}
	}
	logger := opts.Logger
	if logger == nil {
		logger = zap.NewNop()
	}
	queueSize := opts.QueueSize
	if queueSize <= 0 {
		queueSize = AuditDefaultQueueSize
	}
	busy := opts.BusyTimeout
	if busy <= 0 {
		busy = AuditDefaultBusyTimeout
	}
	maxWAL := opts.MaxWALBytes
	if maxWAL <= 0 {
		maxWAL = AuditDefaultMaxWALBytes
	}
	lockPath := filepath.Join(dir, AuditLockFileName)
	lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, &AuditError{Code: AuditCodeStoreLocked, Detail: "open audit lock", Err: err}
	}
	if err := lockAuditFile(lockFile); err != nil {
		_ = lockFile.Close()
		if isAuditLockBusy(err) {
			return nil, fmt.Errorf("%w: %s", ErrAuditStoreLocked, lockPath)
		}
		return nil, &AuditError{Code: AuditCodeStoreLocked, Detail: "lock audit store", Err: err}
	}

	dbPath := filepath.Join(dir, AuditDBFileName)
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		_ = unlockAuditFile(lockFile)
		_ = lockFile.Close()
		return nil, &AuditError{Code: AuditCodeSchemaFailed, Detail: "open sqlite", Err: err}
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	cleanup := func() {
		_ = db.Close()
		_ = unlockAuditFile(lockFile)
		_ = lockFile.Close()
	}
	if err := configureAuditDB(db, busy); err != nil {
		cleanup()
		return nil, err
	}
	if err := migrateAuditSchema(db); err != nil {
		cleanup()
		return nil, err
	}
	s := &AuditStore{
		db:          db,
		dir:         dir,
		dbPath:      dbPath,
		lockPath:    lockPath,
		lockFile:    lockFile,
		logger:      logger,
		queue:       make(chan AuditRecord, queueSize),
		workerDone:  make(chan struct{}),
		closeDone:   make(chan struct{}),
		busyTimeout: busy,
		maxWALBytes: maxWAL,
	}
	go s.runWorker()
	return s, nil
}

func configureAuditDB(db *sql.DB, busy time.Duration) error {
	busyMS := int(busy / time.Millisecond)
	if busyMS <= 0 {
		busyMS = int(AuditDefaultBusyTimeout / time.Millisecond)
	}
	pragmas := []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA synchronous=FULL",
		fmt.Sprintf("PRAGMA busy_timeout=%d", busyMS),
		"PRAGMA foreign_keys=ON",
		"PRAGMA wal_autocheckpoint=256",
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			return &AuditError{Code: AuditCodeSchemaFailed, Detail: "pragma failed", Err: err}
		}
	}
	var journalMode string
	if err := db.QueryRow("PRAGMA journal_mode").Scan(&journalMode); err != nil {
		return &AuditError{Code: AuditCodeSchemaFailed, Detail: "read journal_mode", Err: err}
	}
	if !strings.EqualFold(strings.TrimSpace(journalMode), "wal") {
		return &AuditError{Code: AuditCodeSchemaFailed,
			Detail: "journal_mode expected wal got " + journalMode}
	}
	var syncMode int
	if err := db.QueryRow("PRAGMA synchronous").Scan(&syncMode); err != nil {
		return &AuditError{Code: AuditCodeSchemaFailed, Detail: "read synchronous", Err: err}
	}
	if syncMode != 2 {
		return &AuditError{Code: AuditCodeSchemaFailed,
			Detail: fmt.Sprintf("synchronous expected FULL(2) got %d", syncMode)}
	}
	var bt int
	if err := db.QueryRow("PRAGMA busy_timeout").Scan(&bt); err != nil {
		return &AuditError{Code: AuditCodeSchemaFailed, Detail: "read busy_timeout", Err: err}
	}
	if bt != busyMS {
		return &AuditError{Code: AuditCodeSchemaFailed,
			Detail: fmt.Sprintf("busy_timeout expected %d got %d", busyMS, bt)}
	}
	return nil
}

const auditSchemaTable = `
CREATE TABLE IF NOT EXISTS sandbox_audit_events (
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  event_id TEXT NOT NULL UNIQUE,
  ts TEXT NOT NULL,
  event_time TEXT,
  event_ts_ns INTEGER,
  ingest_time TEXT,
  logical_task_id TEXT,
  task_id TEXT,
  attempt INTEGER,
  principal TEXT,
  event_type TEXT NOT NULL,
  denial_source TEXT NOT NULL,
  source_channel TEXT,
  source_record_id TEXT,
  resource_json TEXT,
  operation TEXT,
  verdict TEXT,
  reason_code TEXT,
  lease_id TEXT,
  applied_revision INTEGER,
  policy_version TEXT,
  parser_version TEXT,
  backend TEXT,
  contract_version TEXT,
  payload_json TEXT,
  acked_at TEXT
);
`

const auditSchemaIndexes = `
CREATE INDEX IF NOT EXISTS idx_sandbox_audit_task ON sandbox_audit_events(logical_task_id, attempt, seq);
CREATE INDEX IF NOT EXISTS idx_sandbox_audit_type ON sandbox_audit_events(event_type, ts);
CREATE INDEX IF NOT EXISTS idx_sandbox_audit_task_attempt_type_time ON sandbox_audit_events(task_id, attempt, event_type, event_time);
CREATE UNIQUE INDEX IF NOT EXISTS idx_sandbox_audit_source_record ON sandbox_audit_events(source_channel, source_record_id) WHERE length(source_channel) > 0 AND length(source_record_id) > 0;
CREATE INDEX IF NOT EXISTS idx_sandbox_audit_unacked ON sandbox_audit_events(seq) WHERE acked_at IS NULL;
CREATE TABLE IF NOT EXISTS sandbox_audit_meta (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
`

func migrateAuditSchema(db *sql.DB) error {
	if _, err := db.Exec(auditSchemaTable); err != nil {
		return &AuditError{Code: AuditCodeSchemaFailed, Detail: "create audit schema", Err: err}
	}
	existing, err := auditTableColumns(db, "sandbox_audit_events")
	if err != nil {
		return err
	}
	for _, col := range []struct {
		name string
		typ  string
	}{
		{"event_time", "TEXT"},
		{"event_ts_ns", "INTEGER"},
		{"ingest_time", "TEXT"},
		{"source_channel", "TEXT"},
		{"source_record_id", "TEXT"},
		{"acked_at", "TEXT"},
	} {
		if _, ok := existing[col.name]; ok {
			continue
		}
		stmt := fmt.Sprintf("ALTER TABLE sandbox_audit_events ADD COLUMN %s %s", col.name, col.typ)
		if _, err := db.Exec(stmt); err != nil {
			return &AuditError{Code: AuditCodeSchemaFailed,
				Detail: "migrate add column " + col.name, Err: err}
		}
	}
	if _, err := db.Exec(auditSchemaIndexes); err != nil {
		return &AuditError{Code: AuditCodeSchemaFailed, Detail: "create audit indexes", Err: err}
	}
	if _, err := db.Exec("PRAGMA user_version=1"); err != nil {
		return &AuditError{Code: AuditCodeSchemaFailed, Detail: "set user_version", Err: err}
	}
	return nil
}

func auditTableColumns(db *sql.DB, table string) (map[string]struct{}, error) {
	rows, err := db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return nil, &AuditError{Code: AuditCodeSchemaFailed, Detail: "table_info", Err: err}
	}
	defer rows.Close()
	out := map[string]struct{}{}
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return nil, &AuditError{Code: AuditCodeSchemaFailed, Detail: "scan table_info", Err: err}
		}
		out[name] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, &AuditError{Code: AuditCodeSchemaFailed, Detail: "table_info rows", Err: err}
	}
	return out, nil
}

const (
	auditSelectColumns = `seq, event_id, ts, event_time, ingest_time, logical_task_id, task_id, attempt, principal, event_type, denial_source, source_channel, source_record_id, resource_json, operation, verdict, reason_code, lease_id, applied_revision, policy_version, parser_version, backend, contract_version, payload_json, acked_at`
	auditInsertSQL     = `INSERT INTO sandbox_audit_events (event_id, ts, event_time, event_ts_ns, ingest_time, logical_task_id, task_id, attempt, principal, event_type, denial_source, source_channel, source_record_id, resource_json, operation, verdict, reason_code, lease_id, applied_revision, policy_version, parser_version, backend, contract_version, payload_json) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
)

func (s *AuditStore) Record(rec AuditRecord) error {
	_, err := s.Append(rec)
	return err
}

func (s *AuditStore) Append(rec AuditRecord) (AuditRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing.Load() || s.closed {
		return rec, &AuditError{Code: AuditCodeStoreClosed, EventType: rec.EventType, Err: ErrAuditStoreClosed}
	}
	stored, dup, err := s.appendLocked(rec)
	if err != nil {
		s.recordWriteFailure(rec.EventType, err.Error(), false)
		return rec, err
	}
	if !dup {
		s.afterAppendLocked()
	}
	return stored, nil
}

func (s *AuditStore) appendLocked(rec AuditRecord) (AuditRecord, bool, error) {
	if s.db == nil || s.closed {
		return rec, false, &AuditError{Code: AuditCodeStoreClosed, EventType: rec.EventType, Err: ErrAuditStoreClosed}
	}
	if s.writeHook != nil {
		if err := s.writeHook("append"); err != nil {
			return rec, false, &AuditError{Code: AuditCodeWriteFailed, EventType: rec.EventType,
				Detail: "injected write failure", Err: err}
		}
	}
	rec.EventType = strings.TrimSpace(rec.EventType)
	if rec.EventType == "" {
		return rec, false, &AuditError{Code: AuditCodeInvalidRecord, Detail: "event_type required"}
	}
	rec = RedactAuditRecord(rec)
	if rec.EventID == "" {
		rec.EventID = uuid.NewString()
	}
	now := time.Now().UTC()
	if strings.TrimSpace(rec.Timestamp) == "" {
		rec.Timestamp = now.Format(time.RFC3339Nano)
	}
	if strings.TrimSpace(rec.IngestTime) == "" {
		rec.IngestTime = now.Format(time.RFC3339Nano)
	}
	rec.Source = model.NormalizeDenialSource(rec.Source)
	rec.SourceChannel = strings.TrimSpace(rec.SourceChannel)
	rec.SourceRecordID = strings.TrimSpace(rec.SourceRecordID)
	eventTime, err := time.Parse(time.RFC3339Nano, rec.Timestamp)
	if err != nil {
		eventTime = now
		rec.Timestamp = now.Format(time.RFC3339Nano)
	}
	eventNS := eventTime.UnixNano()

	if rec.SourceChannel != "" && rec.SourceRecordID != "" {
		existing, err := s.findBySourceLocked(rec.SourceChannel, rec.SourceRecordID)
		if err == nil {
			return existing, true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return rec, false, &AuditError{Code: AuditCodeWriteFailed, EventType: rec.EventType, Err: err}
		}
	}
	var dupSeq int64
	err = s.db.QueryRow("SELECT seq FROM sandbox_audit_events WHERE event_id = ?", rec.EventID).Scan(&dupSeq)
	if err == nil {
		return rec, false, &AuditError{Code: AuditCodeDuplicateEventID, EventType: rec.EventType, Seq: dupSeq}
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return rec, false, &AuditError{Code: AuditCodeWriteFailed, EventType: rec.EventType, Err: err}
	}
	payloadJSON := []byte("{}")
	if len(rec.Payload) > 0 {
		b, err := json.Marshal(rec.Payload)
		if err != nil {
			return rec, false, &AuditError{Code: AuditCodeInvalidRecord, EventType: rec.EventType,
				Detail: "payload marshal failed", Err: err}
		}
		payloadJSON = b
	}
	res, err := s.db.Exec(auditInsertSQL,
		rec.EventID, rec.Timestamp, rec.Timestamp, eventNS, rec.IngestTime,
		rec.LogicalTaskID, rec.TaskID, rec.Attempt, rec.Principal, rec.EventType, string(rec.Source),
		rec.SourceChannel, rec.SourceRecordID, rec.Resource, rec.Operation, rec.Verdict, rec.ReasonCode,
		rec.LeaseID, rec.AppliedRevision, rec.PolicyVersion, rec.ParserVersion, rec.Backend,
		rec.ContractVersion, string(payloadJSON),
	)
	if err != nil {
		return rec, false, &AuditError{Code: AuditCodeWriteFailed, EventType: rec.EventType, Err: err}
	}
	seq, _ := res.LastInsertId()
	rec.Seq = uint64(seq)
	rec.AckedAt = ""
	return rec, false, nil
}

func (s *AuditStore) findBySourceLocked(channel, recordID string) (AuditRecord, error) {
	row := s.db.QueryRow("SELECT "+auditSelectColumns+` FROM sandbox_audit_events WHERE source_channel = ? AND source_record_id = ? ORDER BY seq LIMIT 1`, channel, recordID)
	return scanAuditRecord(row)
}

func scanAuditRecord(scanner interface{ Scan(dest ...any) error }) (AuditRecord, error) {
	var (
		rec                                            AuditRecord
		seq                                            int64
		eventID, ts, eventTime, ingestTime             sql.NullString
		logicalTaskID, taskID, attempt                 sql.NullString
		principal, eventType, denialSource             sql.NullString
		sourceChannel, sourceRecordID, resource        sql.NullString
		operation, verdict, reasonCode, leaseID        sql.NullString
		appliedRevision, policyVersion, parserVersion  sql.NullString
		backend, contractVersion, payloadJSON, ackedAt sql.NullString
	)
	err := scanner.Scan(
		&seq, &eventID, &ts, &eventTime, &ingestTime, &logicalTaskID, &taskID, &attempt,
		&principal, &eventType, &denialSource, &sourceChannel, &sourceRecordID, &resource,
		&operation, &verdict, &reasonCode, &leaseID, &appliedRevision, &policyVersion,
		&parserVersion, &backend, &contractVersion, &payloadJSON, &ackedAt,
	)
	if err != nil {
		return rec, err
	}
	rec.Seq = uint64(seq)
	rec.EventID = eventID.String
	rec.Timestamp = ts.String
	rec.IngestTime = ingestTime.String
	rec.LogicalTaskID = logicalTaskID.String
	rec.TaskID = taskID.String
	rec.Attempt = atoiDefault(attempt.String, 0)
	rec.Principal = principal.String
	rec.EventType = eventType.String
	rec.Source = model.NormalizeDenialSource(model.DenialSource(denialSource.String))
	rec.SourceChannel = sourceChannel.String
	rec.SourceRecordID = sourceRecordID.String
	rec.Resource = resource.String
	rec.Operation = operation.String
	rec.Verdict = verdict.String
	rec.ReasonCode = reasonCode.String
	rec.LeaseID = leaseID.String
	rec.AppliedRevision = atoiDefault(appliedRevision.String, 0)
	rec.PolicyVersion = policyVersion.String
	rec.ParserVersion = parserVersion.String
	rec.Backend = backend.String
	rec.ContractVersion = contractVersion.String
	rec.AckedAt = ackedAt.String
	if strings.TrimSpace(payloadJSON.String) != "" && payloadJSON.String != "{}" {
		var payload map[string]any
		if err := json.Unmarshal([]byte(payloadJSON.String), &payload); err == nil {
			rec.Payload = payload
		}
	}
	return rec, nil
}

func atoiDefault(s string, def int) int {
	if strings.TrimSpace(s) == "" {
		return def
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return v
}

type AuditQuery struct {
	TaskID        string
	LogicalTaskID string
	Attempt       int
	EventType     string
	EventTypes    []string
	Source        model.DenialSource
	AfterSeq      int64
	UnackedOnly   bool
	Limit         int
}

type AuditPage struct {
	Events     []AuditRecord `json:"events"`
	NextCursor int64         `json:"next_cursor"`
	HasMore    bool          `json:"has_more"`
}

func (s *AuditStore) Query(q AuditQuery) (AuditPage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil || s.closed {
		return AuditPage{}, &AuditError{Code: AuditCodeStoreClosed, Err: ErrAuditStoreClosed}
	}
	limit := q.Limit
	if limit <= 0 {
		limit = AuditDefaultQueryLimit
	}
	if limit > AuditMaxQueryLimit {
		limit = AuditMaxQueryLimit
	}
	limit++
	var where []string
	var args []any
	add := func(cond string, vals ...any) {
		where = append(where, cond)
		args = append(args, vals...)
	}
	if strings.TrimSpace(q.TaskID) != "" {
		add("task_id = ?", strings.TrimSpace(q.TaskID))
	}
	if strings.TrimSpace(q.LogicalTaskID) != "" {
		add("logical_task_id = ?", strings.TrimSpace(q.LogicalTaskID))
	}
	if q.Attempt > 0 {
		add("attempt = ?", q.Attempt)
	}
	if strings.TrimSpace(q.EventType) != "" {
		add("event_type = ?", strings.TrimSpace(q.EventType))
	}
	if len(q.EventTypes) > 0 {
		var ph []string
		for _, et := range q.EventTypes {
			et = strings.TrimSpace(et)
			if et == "" {
				continue
			}
			ph = append(ph, "?")
			args = append(args, et)
		}
		if len(ph) > 0 {
			where = append(where, "event_type IN ("+strings.Join(ph, ", ")+")")
		}
	}
	if q.Source != "" {
		add("denial_source = ?", string(model.NormalizeDenialSource(q.Source)))
	}
	if q.AfterSeq > 0 {
		add("seq > ?", q.AfterSeq)
	}
	if q.UnackedOnly {
		where = append(where, "acked_at IS NULL")
	}
	stmt := "SELECT " + auditSelectColumns + " FROM sandbox_audit_events"
	if len(where) > 0 {
		stmt += " WHERE " + strings.Join(where, " AND ")
	}
	stmt += " ORDER BY seq ASC LIMIT ?"
	args = append(args, limit)
	rows, err := s.db.Query(stmt, args...)
	if err != nil {
		return AuditPage{}, &AuditError{Code: AuditCodeQueryFailed, Err: err}
	}
	defer rows.Close()
	page := AuditPage{NextCursor: q.AfterSeq}
	for rows.Next() {
		rec, err := scanAuditRecord(rows)
		if err != nil {
			return AuditPage{}, &AuditError{Code: AuditCodeQueryFailed, Err: err}
		}
		page.Events = append(page.Events, rec)
	}
	if err := rows.Err(); err != nil {
		return AuditPage{}, &AuditError{Code: AuditCodeQueryFailed, Err: err}
	}
	if len(page.Events) > limit-1 {
		page.Events = page.Events[:limit-1]
		page.HasMore = true
	}
	if len(page.Events) > 0 {
		page.NextCursor = int64(page.Events[len(page.Events)-1].Seq)
	}
	return page, nil
}

const auditMetaConsumerCursor = "consumer_cursor"

func (s *AuditStore) Ack(seq int64) (int64, error) {
	if seq < 0 {
		return 0, &AuditError{Code: AuditCodeInvalidRecord, Detail: "ack seq must be >= 0"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil || s.closed {
		return 0, &AuditError{Code: AuditCodeStoreClosed, Err: ErrAuditStoreClosed}
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.db.Exec("UPDATE sandbox_audit_events SET acked_at = ? WHERE seq <= ? AND acked_at IS NULL", now, seq)
	if err != nil {
		return 0, &AuditError{Code: AuditCodeWriteFailed, Detail: "ack", Err: err}
	}
	n, _ := res.RowsAffected()
	cur, err := s.cursorLocked()
	if err != nil {
		return n, err
	}
	if seq > cur {
		if _, err := s.db.Exec(`INSERT INTO sandbox_audit_meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, auditMetaConsumerCursor, strconv.FormatInt(seq, 10)); err != nil {
			return n, &AuditError{Code: AuditCodeWriteFailed, Detail: "ack cursor", Err: err}
		}
	}
	return n, nil
}

func (s *AuditStore) AckUpTo(seq int64) (int64, error) { return s.Ack(seq) }

func (s *AuditStore) Cursor() (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil || s.closed {
		return 0, &AuditError{Code: AuditCodeStoreClosed, Err: ErrAuditStoreClosed}
	}
	return s.cursorLocked()
}

func (s *AuditStore) cursorLocked() (int64, error) {
	var raw string
	err := s.db.QueryRow("SELECT value FROM sandbox_audit_meta WHERE key = ?", auditMetaConsumerCursor).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, &AuditError{Code: AuditCodeQueryFailed, Detail: "cursor", Err: err}
	}
	v, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil {
		return 0, nil
	}
	return v, nil
}

type AuditRetentionOptions struct {
	RetentionDays int
	Now           time.Time
	ActiveTaskIDs []string
}

type AuditRetentionResult struct {
	Cutoff          string `json:"cutoff"`
	RetentionDays   int    `json:"retention_days"`
	Deleted         int64  `json:"deleted"`
	RetainedUnacked int64  `json:"retained_unacked"`
	RetainedActive  int64  `json:"retained_active"`
	RetainedRecent  int64  `json:"retained_recent"`
	ActionEventID   string `json:"action_event_id,omitempty"`
}

// Cleanup 清理超过保留期的已 ack 事件；不删未 ack、不删活跃任务关联事件；清理动作本身写审计。
func (s *AuditStore) Cleanup(opts AuditRetentionOptions) (AuditRetentionResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil || s.closed {
		return AuditRetentionResult{}, &AuditError{Code: AuditCodeStoreClosed, Err: ErrAuditStoreClosed}
	}
	if s.writeHook != nil {
		if err := s.writeHook("cleanup"); err != nil {
			return AuditRetentionResult{}, &AuditError{Code: AuditCodeCleanupFailed, Detail: "injected cleanup failure", Err: err}
		}
	}
	days := opts.RetentionDays
	if days <= 0 {
		days = AuditDefaultRetentionDays
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	now = now.UTC()
	cutoff := now.Add(-time.Duration(days) * 24 * time.Hour)
	cutoffNS := cutoff.UnixNano()
	result := AuditRetentionResult{
		Cutoff:        cutoff.Format(time.RFC3339Nano),
		RetentionDays: days,
	}
	totalAll, err := s.countLocked("SELECT COUNT(*) FROM sandbox_audit_events")
	if err != nil {
		return result, &AuditError{Code: AuditCodeCleanupFailed, Detail: "count all", Err: err}
	}
	totalOld, err := s.countLocked("SELECT COUNT(*) FROM sandbox_audit_events WHERE event_ts_ns > 0 AND event_ts_ns < ?", cutoffNS)
	if err != nil {
		return result, &AuditError{Code: AuditCodeCleanupFailed, Detail: "count old", Err: err}
	}
	unackedOld, err := s.countLocked("SELECT COUNT(*) FROM sandbox_audit_events WHERE event_ts_ns > 0 AND event_ts_ns < ? AND acked_at IS NULL", cutoffNS)
	if err != nil {
		return result, &AuditError{Code: AuditCodeCleanupFailed, Detail: "count unacked", Err: err}
	}
	result.RetainedUnacked = unackedOld
	result.RetainedRecent = totalAll - totalOld
	if result.RetainedRecent < 0 {
		result.RetainedRecent = 0
	}

	where := []string{"event_ts_ns > 0", "event_ts_ns < ?", "acked_at IS NOT NULL"}
	args := []any{cutoffNS}
	active := dedupeStrings(opts.ActiveTaskIDs)
	if len(active) > 0 {
		ph := strings.TrimSuffix(strings.Repeat("?,", len(active)), ",")
		activeCond := "(task_id IS NULL OR task_id NOT IN (" + ph + ")) AND (logical_task_id IS NULL OR logical_task_id NOT IN (" + ph + "))"
		activeCountSQL := "SELECT COUNT(*) FROM sandbox_audit_events WHERE event_ts_ns > 0 AND event_ts_ns < ? AND (task_id IN (" + ph + ") OR logical_task_id IN (" + ph + "))"
		countArgs := []any{cutoffNS}
		for _, id := range active {
			countArgs = append(countArgs, id)
		}
		for _, id := range active {
			countArgs = append(countArgs, id)
		}
		result.RetainedActive, err = s.countLocked(activeCountSQL, countArgs...)
		if err != nil {
			return result, &AuditError{Code: AuditCodeCleanupFailed, Detail: "count active", Err: err}
		}
		where = append(where, activeCond)
		for _, id := range active {
			args = append(args, id)
		}
		for _, id := range active {
			args = append(args, id)
		}
	}
	delSQL := "DELETE FROM sandbox_audit_events WHERE " + strings.Join(where, " AND ")
	res, err := s.db.Exec(delSQL, args...)
	if err != nil {
		return result, &AuditError{Code: AuditCodeCleanupFailed, Detail: "delete expired", Err: err}
	}
	result.Deleted, _ = res.RowsAffected()

	action, _, err := s.appendLocked(AuditRecord{
		EventType:  AuditEventTypeRetentionCleanup,
		Source:     model.DenialSourcePolicy,
		Timestamp:  now.Format(time.RFC3339Nano),
		Principal:  "host",
		Verdict:    "observe",
		ReasonCode: "retention_cleanup",
		Payload: map[string]any{
			"audited_action":           "retention_cleanup",
			"cleanup_deleted":          result.Deleted,
			"cleanup_cutoff":           result.Cutoff,
			"cleanup_retained_unacked": result.RetainedUnacked,
			"cleanup_retained_active":  result.RetainedActive,
			"cleanup_retained_recent":  result.RetainedRecent,
			"retention_days":           result.RetentionDays,
		},
	})
	if err != nil {
		return result, &AuditError{Code: AuditCodeCleanupFailed, Detail: "cleanup audit action failed", Err: err}
	}
	result.ActionEventID = action.EventID
	s.afterAppendLocked()
	return result, nil
}

func (s *AuditStore) countLocked(query string, args ...any) (int64, error) {
	var n int64
	if err := s.db.QueryRow(query, args...).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

func dedupeStrings(in []string) []string {
	var out []string
	seen := map[string]struct{}{}
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}

// Export 将查询结果以 JSONL 写到 w，并追加一条 audit_export 动作审计（导出动作留痕）。
func (s *AuditStore) Export(q AuditQuery, w io.Writer) (int, error) {
	if w == nil {
		return 0, &AuditError{Code: AuditCodeExportFailed, Detail: "nil export writer"}
	}
	if q.Limit <= 0 || q.Limit > 500 {
		q.Limit = 500
	}
	cursor := q.AfterSeq
	total := 0
	for {
		pageQ := q
		pageQ.AfterSeq = cursor
		page, err := s.Query(pageQ)
		if err != nil {
			return total, &AuditError{Code: AuditCodeExportFailed, Detail: "export query", Err: err}
		}
		for _, rec := range page.Events {
			b, err := json.Marshal(rec)
			if err != nil {
				return total, &AuditError{Code: AuditCodeExportFailed, Detail: "export marshal", Err: err}
			}
			if _, err := w.Write(append(b, byte('\n'))); err != nil {
				return total, &AuditError{Code: AuditCodeExportFailed, Detail: "export write", Err: err}
			}
			total++
		}
		if !page.HasMore || len(page.Events) == 0 {
			break
		}
		cursor = page.NextCursor
	}
	filterParts := []string{}
	if strings.TrimSpace(q.TaskID) != "" {
		filterParts = append(filterParts, "task_id="+strings.TrimSpace(q.TaskID))
	}
	if strings.TrimSpace(q.EventType) != "" {
		filterParts = append(filterParts, "event_type="+strings.TrimSpace(q.EventType))
	}
	if q.Source != "" {
		filterParts = append(filterParts, "denial_source="+string(model.NormalizeDenialSource(q.Source)))
	}
	if q.AfterSeq > 0 {
		filterParts = append(filterParts, "after_seq="+strconv.FormatInt(q.AfterSeq, 10))
	}
	action := AuditRecord{
		EventType:  AuditEventTypeExport,
		Source:     model.DenialSourcePolicy,
		Principal:  "host",
		Verdict:    "observe",
		ReasonCode: "audit_export",
		Payload: map[string]any{
			"audited_action": "export",
			"export_count":   total,
			"export_format":  "jsonl",
			"export_filter":  strings.Join(filterParts, ";"),
		},
	}
	stored, err := s.Append(action)
	if err != nil {
		return total, &AuditError{Code: AuditCodeExportFailed, Detail: "export audit action failed", Err: err}
	}
	_ = stored
	return total, nil
}

func (s *AuditStore) Enqueue(rec AuditRecord) error {
	rec.EventType = strings.TrimSpace(rec.EventType)
	if rec.EventType == "" {
		return &AuditError{Code: AuditCodeInvalidRecord, Detail: "event_type required"}
	}
	rec = RedactAuditRecord(rec)
	s.qMu.Lock()
	if s.closing.Load() {
		s.qMu.Unlock()
		return &AuditError{Code: AuditCodeStoreClosed, EventType: rec.EventType, Err: ErrAuditStoreClosed}
	}
	select {
	case s.queue <- rec:
		s.qMu.Unlock()
		return nil
	default:
		capN := cap(s.queue)
		s.qMu.Unlock()
		s.recordWriteFailure(rec.EventType, "queue full", true)
		return fmt.Errorf("%w (cap=%d)", ErrAuditQueueFull, capN)
	}
}

func (s *AuditStore) runWorker() {
	defer close(s.workerDone)
	for rec := range s.queue {
		s.mu.Lock()
		if s.db == nil || s.closed {
			s.mu.Unlock()
			s.recordWriteFailure(rec.EventType, "store closed while draining queue", true)
			continue
		}
		_, dup, err := s.appendLocked(rec)
		if err != nil {
			s.mu.Unlock()
			s.recordWriteFailure(rec.EventType, err.Error(), true)
			continue
		}
		if !dup {
			s.afterAppendLocked()
		}
		s.mu.Unlock()
	}
}

func (s *AuditStore) recordWriteFailure(eventType, detail string, dropped bool) {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	safe := RedactAuditString(detail)
	if len(safe) > 300 {
		safe = safe[:300]
	}
	s.healthMu.Lock()
	s.writeFailures++
	if dropped {
		s.dropped.Add(1)
		s.lastDropAt = now
	}
	s.degraded = true
	s.lastError = safe
	s.lastFailureAt = now
	s.healthMu.Unlock()
	if dropped {
		s.logger.Warn("sandbox audit event dropped",
			zap.String("event_type", eventType), zap.String("detail", safe))
	} else {
		s.logger.Warn("sandbox audit write failed (caller must fail-closed)",
			zap.String("event_type", eventType), zap.String("detail", safe))
	}
}

func (s *AuditStore) noteHealthError(detail string) {
	safe := RedactAuditString(detail)
	if len(safe) > 300 {
		safe = safe[:300]
	}
	s.healthMu.Lock()
	s.degraded = true
	s.lastError = safe
	s.healthMu.Unlock()
	s.logger.Warn("sandbox audit health degraded", zap.String("detail", safe))
}

func (s *AuditStore) DroppedCount() int64 { return s.dropped.Load() }

func (s *AuditStore) Health() AuditHealth {
	s.qMu.Lock()
	qlen := len(s.queue)
	qcap := cap(s.queue)
	s.qMu.Unlock()
	closed := s.closedFlag.Load()
	s.healthMu.Lock()
	h := AuditHealth{
		Dropped:       s.dropped.Load(),
		WriteFailures: s.writeFailures,
		QueueLen:      qlen,
		QueueCap:      qcap,
		Degraded:      s.degraded,
		LastError:     s.lastError,
		LastFailureAt: s.lastFailureAt,
		LastDropAt:    s.lastDropAt,
		Closed:        closed,
	}
	s.healthMu.Unlock()
	return h
}

func (s *AuditStore) Close() error {
	s.qMu.Lock()
	if s.closing.Load() {
		done := s.closeDone
		s.qMu.Unlock()
		if done != nil {
			<-done
		}
		return nil
	}
	s.closing.Store(true)
	close(s.queue)
	done := s.closeDone
	s.qMu.Unlock()

	<-s.workerDone

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	var firstErr error
	if s.db != nil {
		if _, err := s.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
			firstErr = &AuditError{Code: AuditCodeWriteFailed, Detail: "close checkpoint", Err: err}
		}
		if err := s.db.Close(); err != nil && firstErr == nil {
			firstErr = &AuditError{Code: AuditCodeWriteFailed, Detail: "close db", Err: err}
		}
		s.db = nil
	}
	if s.lockFile != nil {
		if err := unlockAuditFile(s.lockFile); err != nil && firstErr == nil {
			firstErr = &AuditError{Code: AuditCodeStoreLocked, Detail: "unlock", Err: err}
		}
		if err := s.lockFile.Close(); err != nil && firstErr == nil {
			firstErr = &AuditError{Code: AuditCodeStoreLocked, Detail: "close lock file", Err: err}
		}
		s.lockFile = nil
	}
	s.closed = true
	s.closedFlag.Store(true)
	if done != nil {
		close(done)
	}
	return firstErr
}

// ReleaseWriterLockForHandoff 临时释放审计库的单写者独占锁文件（自重启交接用）。
//
// 为什么需要：自重启时旧实例先 spawn 新实例、再等新实例报到（最长
// restartReadyTimeout）才退出；而新实例启动装配第一件事就是打开审计库并抢
// 同一把独占锁。旧实例若不先让出这把锁，新实例会立刻
// `sandbox_audit_open_failed: already locked by another writer` 退出，重启
// 永远失败并回滚。DB 连接保持打开（WAL 允许多连接），只释放锁文件；
// 交接窗口内旧实例不应再写审计（新实例已持有锁）。
//
// 幂等：未持锁时 no-op。
func (s *AuditStore) ReleaseWriterLockForHandoff() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.lockFile == nil {
		return nil
	}
	f := s.lockFile
	s.lockFile = nil
	uerr := unlockAuditFile(f)
	cerr := f.Close()
	if uerr != nil {
		return uerr
	}
	return cerr
}

// ReacquireWriterLockAfterFailedHandoff 在新实例未就绪、旧实例将回滚继续服务时
// 重新取得审计库独占写者锁。幂等：已持锁或已关闭时 no-op。
func (s *AuditStore) ReacquireWriterLockAfterFailedHandoff() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.lockFile != nil {
		return nil
	}
	f, err := os.OpenFile(s.lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return &AuditError{Code: AuditCodeStoreLocked, Detail: "open audit lock", Err: err}
	}
	if err := lockAuditFile(f); err != nil {
		_ = f.Close()
		if isAuditLockBusy(err) {
			return fmt.Errorf("%w: %s", ErrAuditStoreLocked, s.lockPath)
		}
		return &AuditError{Code: AuditCodeStoreLocked, Detail: "lock audit store", Err: err}
	}
	s.lockFile = f
	return nil
}

func (s *AuditStore) afterAppendLocked() {
	s.appendCount++
	need := s.appendCount%64 == 0
	if !need && s.maxWALBytes > 0 {
		if st, err := os.Stat(s.dbPath + "-wal"); err == nil && st.Size() >= s.maxWALBytes {
			need = true
		}
	}
	if !need {
		return
	}
	if err := s.checkpointLocked(); err != nil {
		s.noteHealthError("wal checkpoint: " + err.Error())
	}
}

func (s *AuditStore) checkpointLocked() error {
	if s.db == nil {
		return ErrAuditStoreClosed
	}
	if _, err := s.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		return err
	}
	return nil
}

func (s *AuditStore) Checkpoint() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil || s.closed {
		return &AuditError{Code: AuditCodeStoreClosed, Err: ErrAuditStoreClosed}
	}
	if err := s.checkpointLocked(); err != nil {
		return &AuditError{Code: AuditCodeWriteFailed, Detail: "wal checkpoint", Err: err}
	}
	return nil
}
