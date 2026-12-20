package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// newTestHandler creates an isolated temporary SQLite database and HTTP handler for a single test.
// t.TempDir() and t.Cleanup() guarantee every test starts clean and never touches flashlight.db.
func newTestHandler(t *testing.T) (http.Handler, *sql.DB) {
	t.Helper()

	dbPath := filepath.Join(t.TempDir(), "test.db")
	db, err := openDB(dbPath)
	if err != nil {
		t.Fatalf("openDB failed: %v", err)
	}
	t.Cleanup(func() {
		_ = db.Close()
	})

	if err := initDB(db); err != nil {
		t.Fatalf("initDB failed: %v", err)
	}

	srv := &Server{db: db, broker: newEventBroker()}
	t.Cleanup(func() {
		srv.broker.closeAll()
	})
	return srv.routes(t.TempDir()), db
}

// doRequest executes an in-memory HTTP request against handler and returns the recorded response.
func doRequest(t *testing.T, handler http.Handler, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func decodeJSON[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("failed to decode JSON %q: %v", rec.Body.String(), err)
	}
	return out
}

func TestInitDBMigrations(t *testing.T) {
	t.Run("idempotent on fresh database", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "fresh.db")
		db, err := openDB(dbPath)
		if err != nil {
			t.Fatalf("openDB: %v", err)
		}
		defer db.Close()

		if err := initDB(db); err != nil {
			t.Fatalf("first initDB: %v", err)
		}
		if err := initDB(db); err != nil {
			t.Fatalf("second initDB: %v", err)
		}
	})

	t.Run("upgrades legacy schema and deduplicates readings", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "legacy.db")
		db, err := openDB(dbPath)
		if err != nil {
			t.Fatalf("openDB: %v", err)
		}
		defer db.Close()

		// Simulate an older DB missing capacity_mah / energy_mwh and having a non-unique index with duplicates
		legacySchema := `
			CREATE TABLE runs (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				name TEXT NOT NULL,
				flashlight TEXT DEFAULT '',
				battery TEXT DEFAULT '',
				mode_label TEXT DEFAULT '',
				ambient_temp_c REAL,
				started_at INTEGER NOT NULL,
				ended_at INTEGER,
				notes TEXT DEFAULT ''
			);
			CREATE TABLE readings (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				run_id INTEGER NOT NULL,
				timestamp INTEGER NOT NULL,
				lux REAL,
				temp_c REAL,
				voltage_v REAL,
				current_ma REAL,
				FOREIGN KEY (run_id) REFERENCES runs(id) ON DELETE CASCADE
			);
			CREATE INDEX idx_readings_run_time ON readings(run_id, timestamp);
			INSERT INTO runs (id, name, started_at) VALUES (1, 'Legacy Run', 1700000000);
			INSERT INTO readings (run_id, timestamp, voltage_v) VALUES (1, 1700000001, 4.10);
			INSERT INTO readings (run_id, timestamp, voltage_v) VALUES (1, 1700000001, 4.05);
			INSERT INTO readings (run_id, timestamp, voltage_v) VALUES (1, 1700000002, 4.00);
		`
		if _, err := db.Exec(legacySchema); err != nil {
			t.Fatalf("seed legacy schema: %v", err)
		}

		if err := initDB(db); err != nil {
			t.Fatalf("initDB migration failed: %v", err)
		}

		// Verify duplicate row was removed and earliest row (4.10V) was kept
		var count int
		if err := db.QueryRow(`SELECT COUNT(*) FROM readings WHERE run_id = 1`).Scan(&count); err != nil {
			t.Fatalf("count readings: %v", err)
		}
		if count != 2 {
			t.Fatalf("expected 2 deduplicated readings, got %d", count)
		}

		var keptVoltage float64
		if err := db.QueryRow(`SELECT voltage_v FROM readings WHERE run_id = 1 AND timestamp = 1700000001`).Scan(&keptVoltage); err != nil {
			t.Fatalf("read kept voltage: %v", err)
		}
		if keptVoltage != 4.10 {
			t.Fatalf("expected earliest reading 4.10V to be kept, got %.2f", keptVoltage)
		}

		// Verify new columns exist and UNIQUE index rejects duplicates
		if _, err := db.Exec(`
			INSERT INTO readings (run_id, timestamp, capacity_mah, energy_mwh)
			VALUES (1, 1700000003, 1.5, 5.8)`); err != nil {
			t.Fatalf("expected migrated capacity_mah/energy_mwh columns to work: %v", err)
		}
		if _, err := db.Exec(`
			INSERT INTO readings (run_id, timestamp, voltage_v)
			VALUES (1, 1700000001, 3.99)`); err == nil {
			t.Fatalf("expected UNIQUE index to reject duplicate (run_id, timestamp)")
		}
	})
}

func TestRunLifecycle(t *testing.T) {
	handler, _ := newTestHandler(t)

	// Empty DB returns [] (not null)
	rec := doRequest(t, handler, http.MethodGet, "/api/runs", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/runs status = %d, want 200", rec.Code)
	}
	if strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("GET /api/runs body = %q, want []", rec.Body.String())
	}

	// Malformed JSON returns 400
	rec = doRequest(t, handler, http.MethodPost, "/api/runs/start", "{bad-json")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST /api/runs/start invalid JSON status = %d, want 400", rec.Code)
	}

	// Start first run with metadata
	rec = doRequest(t, handler, http.MethodPost, "/api/runs/start",
		`{"name":"High Mode","flashlight":"Convoy S2+","battery":"18650","mode_label":"High","ambient_temp_c":25.5}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("start run 1 status = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	run1 := decodeJSON[Run](t, rec)
	if run1.ID != 1 || run1.Name != "High Mode" || run1.EndedAt != nil {
		t.Fatalf("unexpected run1: %+v", run1)
	}

	// Starting a second run with empty body defaults name and auto-closes run 1
	rec = doRequest(t, handler, http.MethodPost, "/api/runs/start", "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("start run 2 status = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	run2 := decodeJSON[Run](t, rec)
	if run2.ID != 2 || run2.Name != "Untitled Run" || run2.EndedAt != nil {
		t.Fatalf("unexpected run2: %+v", run2)
	}

	// Verify run 1 was automatically ended while run 2 is still live
	rec = doRequest(t, handler, http.MethodGet, "/api/runs", "")
	runs := decodeJSON[[]Run](t, rec)
	if len(runs) != 2 {
		t.Fatalf("expected 2 runs, got %d", len(runs))
	}
	var foundRun1, foundRun2 bool
	for _, r := range runs {
		if r.ID == 1 {
			foundRun1 = true
			if r.EndedAt == nil {
				t.Fatalf("expected run 1 to be auto-closed when run 2 started")
			}
		}
		if r.ID == 2 {
			foundRun2 = true
			if r.EndedAt != nil {
				t.Fatalf("expected run 2 to remain active")
			}
		}
	}
	if !foundRun1 || !foundRun2 {
		t.Fatalf("missing expected runs in list: %+v", runs)
	}

	// Stop active run
	rec = doRequest(t, handler, http.MethodPost, "/api/runs/stop", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("stop status = %d, want 200", rec.Code)
	}
	stopResp := decodeJSON[map[string]any](t, rec)
	if stopResp["stopped_runs"] != float64(1) {
		t.Fatalf("stopped_runs = %v, want 1", stopResp["stopped_runs"])
	}

	// Stopping again is a clean no-op
	rec = doRequest(t, handler, http.MethodPost, "/api/runs/stop", "")
	stopResp = decodeJSON[map[string]any](t, rec)
	if stopResp["stopped_runs"] != float64(0) {
		t.Fatalf("second stop stopped_runs = %v, want 0", stopResp["stopped_runs"])
	}
}

func TestPostReading(t *testing.T) {
	handler, db := newTestHandler(t)

	// 1. No active run -> 409 Conflict
	rec := doRequest(t, handler, http.MethodPost, "/api/readings", `{"timestamp":1765000000,"voltage_v":4.1}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("reading without active run status = %d, want 409", rec.Code)
	}

	// Start an active run
	rec = doRequest(t, handler, http.MethodPost, "/api/runs/start", `{"name":"Ingest Test"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("start run failed: %d", rec.Code)
	}
	startedRun := decodeJSON[Run](t, rec)

	// 2. Normal reading -> 201 Created ("ok") with run_id + run_started_at
	payload := `{"timestamp":1765000010,"lux":123.5,"temp_c":38.2,"voltage_v":3.912,"current_ma":450.12,"capacity_mah":12.345,"energy_mwh":48.912}`
	rec = doRequest(t, handler, http.MethodPost, "/api/readings", payload)
	if rec.Code != http.StatusCreated {
		t.Fatalf("normal reading status = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	resp := decodeJSON[map[string]any](t, rec)
	if resp["status"] != "ok" || resp["run_id"] != float64(startedRun.ID) || resp["run_started_at"] != float64(startedRun.StartedAt) {
		t.Fatalf("unexpected ok response: %+v (want run_id=%d, run_started_at=%d)", resp, startedRun.ID, startedRun.StartedAt)
	}

	// 3. Duplicate (run_id, timestamp) -> 201 Created ("duplicate_ignored") so ESP32 dequeues it
	rec = doRequest(t, handler, http.MethodPost, "/api/readings", payload)
	if rec.Code != http.StatusCreated {
		t.Fatalf("duplicate reading status = %d, want 201", rec.Code)
	}
	resp = decodeJSON[map[string]any](t, rec)
	if resp["status"] != "duplicate_ignored" || resp["run_id"] != float64(startedRun.ID) || resp["run_started_at"] != float64(startedRun.StartedAt) {
		t.Fatalf("unexpected duplicate response: %+v", resp)
	}

	// 4. Timestamp 0 triggers server-side Unix epoch fallback, and null sensor fields are preserved
	rec = doRequest(t, handler, http.MethodPost, "/api/readings",
		`{"timestamp":0,"lux":null,"temp_c":null,"voltage_v":3.9,"current_ma":null,"capacity_mah":null,"energy_mwh":null}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("fallback timestamp reading status = %d, want 201", rec.Code)
	}

	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM readings`).Scan(&count); err != nil {
		t.Fatalf("count readings: %v", err)
	}
	if count != 2 {
		t.Fatalf("expected 2 stored readings (1 normal + 1 fallback), got %d", count)
	}

	// Verify the fallback reading has a valid non-zero timestamp and null lux
	var ts int64
	var lux sql.NullFloat64
	if err := db.QueryRow(`SELECT timestamp, lux FROM readings WHERE timestamp != 1765000010`).Scan(&ts, &lux); err != nil {
		t.Fatalf("query fallback reading: %v", err)
	}
	if ts <= 1700000000 {
		t.Fatalf("expected server fallback timestamp > 1700000000, got %d", ts)
	}
	if lux.Valid {
		t.Fatalf("expected null lux to stay NULL in DB, got %v", lux.Float64)
	}

	// 5. Invalid JSON -> 400 Bad Request
	rec = doRequest(t, handler, http.MethodPost, "/api/readings", `not-json`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid JSON status = %d, want 400", rec.Code)
	}

	// 6. Oversized payload (> 64 KiB) -> 413 Request Entity Too Large
	oversized := `{"timestamp":1765000099,"padding":"` + string(bytes.Repeat([]byte("a"), 70*1024)) + `"}`
	rec = doRequest(t, handler, http.MethodPost, "/api/readings", oversized)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized payload status = %d, want 413", rec.Code)
	}
}

func TestGetRunData(t *testing.T) {
	handler, _ := newTestHandler(t)

	rec := doRequest(t, handler, http.MethodPost, "/api/runs/start", `{"name":"Chart Run"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("start run failed: %d", rec.Code)
	}

	// Insert out-of-order timestamps to verify ORDER BY timestamp ASC
	for _, body := range []string{
		`{"timestamp":1765000030,"voltage_v":3.80}`,
		`{"timestamp":1765000010,"voltage_v":4.00}`,
		`{"timestamp":1765000020,"voltage_v":3.90}`,
	} {
		rec = doRequest(t, handler, http.MethodPost, "/api/readings", body)
		if rec.Code != http.StatusCreated {
			t.Fatalf("insert reading failed: %d", rec.Code)
		}
	}

	// Full query returns sorted readings
	rec = doRequest(t, handler, http.MethodGet, "/api/runs/1/data", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/runs/1/data status = %d, want 200", rec.Code)
	}
	var full struct {
		Run      Run       `json:"run"`
		Readings []Reading `json:"readings"`
	}
	full = decodeJSON[struct {
		Run      Run       `json:"run"`
		Readings []Reading `json:"readings"`
	}](t, rec)

	if full.Run.ID != 1 || len(full.Readings) != 3 {
		t.Fatalf("unexpected full response: run=%+v len=%d", full.Run, len(full.Readings))
	}
	if full.Readings[0].Timestamp != 1765000010 || full.Readings[2].Timestamp != 1765000030 {
		t.Fatalf("readings not sorted ascending: %+v", full.Readings)
	}

	// Incremental ?since= query returns strictly timestamp > since
	rec = doRequest(t, handler, http.MethodGet, "/api/runs/1/data?since=1765000010", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET with since status = %d, want 200", rec.Code)
	}
	inc := decodeJSON[struct {
		Run      Run       `json:"run"`
		Readings []Reading `json:"readings"`
	}](t, rec)
	if len(inc.Readings) != 2 || inc.Readings[0].Timestamp != 1765000020 {
		t.Fatalf("unexpected incremental readings: %+v", inc.Readings)
	}

	// Error cases
	for _, tc := range []struct {
		path string
		want int
	}{
		{"/api/runs/0/data", http.StatusBadRequest},
		{"/api/runs/-5/data", http.StatusBadRequest},
		{"/api/runs/abc/data", http.StatusBadRequest},
		{"/api/runs/999/data", http.StatusNotFound},
		{"/api/runs/1/data?since=nope", http.StatusBadRequest},
	} {
		rec = doRequest(t, handler, http.MethodGet, tc.path, "")
		if rec.Code != tc.want {
			t.Errorf("GET %s status = %d, want %d", tc.path, rec.Code, tc.want)
		}
	}
}

func TestDeleteRuns(t *testing.T) {
	handler, db := newTestHandler(t)

	// Start run 1 + add a reading
	doRequest(t, handler, http.MethodPost, "/api/runs/start", `{"name":"Run 1"}`)
	doRequest(t, handler, http.MethodPost, "/api/readings", `{"timestamp":1765000001,"voltage_v":4.1}`)

	// Active run cannot be deleted individually or via bulk delete
	if rec := doRequest(t, handler, http.MethodDelete, "/api/runs/1", ""); rec.Code != http.StatusConflict {
		t.Fatalf("DELETE active run status = %d, want 409", rec.Code)
	}
	if rec := doRequest(t, handler, http.MethodDelete, "/api/runs", ""); rec.Code != http.StatusConflict {
		t.Fatalf("DELETE all runs while active status = %d, want 409", rec.Code)
	}

	// Stop run 1, then delete it -> 204 and cascades readings
	doRequest(t, handler, http.MethodPost, "/api/runs/stop", "")
	if rec := doRequest(t, handler, http.MethodDelete, "/api/runs/1", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE stopped run status = %d, want 204", rec.Code)
	}
	if rec := doRequest(t, handler, http.MethodGet, "/api/runs/1/data", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("GET deleted run status = %d, want 404", rec.Code)
	}

	var remainingReadings int
	if err := db.QueryRow(`SELECT COUNT(*) FROM readings`).Scan(&remainingReadings); err != nil {
		t.Fatalf("count readings: %v", err)
	}
	if remainingReadings != 0 {
		t.Fatalf("expected readings to be removed with run, got %d", remainingReadings)
	}

	// Delete non-existent or invalid run IDs
	if rec := doRequest(t, handler, http.MethodDelete, "/api/runs/999", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("DELETE missing run status = %d, want 404", rec.Code)
	}
	if rec := doRequest(t, handler, http.MethodDelete, "/api/runs/0", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("DELETE id=0 status = %d, want 400", rec.Code)
	}

	// Create two stopped runs, then DELETE /api/runs clears everything and resets IDs
	doRequest(t, handler, http.MethodPost, "/api/runs/start", `{"name":"Run A"}`)
	doRequest(t, handler, http.MethodPost, "/api/runs/start", `{"name":"Run B"}`)
	doRequest(t, handler, http.MethodPost, "/api/runs/stop", "")

	if rec := doRequest(t, handler, http.MethodDelete, "/api/runs", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE /api/runs status = %d, want 204", rec.Code)
	}

	rec := doRequest(t, handler, http.MethodPost, "/api/runs/start", `{"name":"Fresh Run"}`)
	fresh := decodeJSON[Run](t, rec)
	if fresh.ID != 1 {
		t.Fatalf("expected sequence reset to ID=1 after DELETE /api/runs, got ID=%d", fresh.ID)
	}
}

func TestLoadConfig(t *testing.T) {
	emptyEnv := func(string) string { return "" }

	// 1. Defaults
	cfg, err := loadConfig(nil, emptyEnv)
	if err != nil {
		t.Fatalf("defaults error: %v", err)
	}
	if cfg.Addr != ":8080" || cfg.DBPath != "flashlight.db" || cfg.StaticDir != "./static" {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}

	// 2. Environment variables override defaults
	env := map[string]string{
		"FLOG_ADDR":   "127.0.0.1:9090",
		"FLOG_DB":     "/tmp/custom.db",
		"FLOG_STATIC": "/tmp/static",
	}
	cfg, err = loadConfig(nil, func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("env override error: %v", err)
	}
	if cfg.Addr != "127.0.0.1:9090" || cfg.DBPath != "/tmp/custom.db" || cfg.StaticDir != "/tmp/static" {
		t.Fatalf("unexpected env config: %+v", cfg)
	}

	// 3. CLI flags override environment variables
	cfg, err = loadConfig([]string{"-addr", ":7070", "-db", "flag.db"}, func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("flag override error: %v", err)
	}
	if cfg.Addr != ":7070" || cfg.DBPath != "flag.db" || cfg.StaticDir != "/tmp/static" {
		t.Fatalf("unexpected flag config: %+v", cfg)
	}
}

type syncSSERecorder struct {
	mu      sync.Mutex
	header  http.Header
	status  int
	buf     bytes.Buffer
	flushed chan struct{}
}

func newSyncSSERecorder() *syncSSERecorder {
	return &syncSSERecorder{
		header:  make(http.Header),
		flushed: make(chan struct{}, 16),
	}
}

func (r *syncSSERecorder) Header() http.Header { return r.header }

func (r *syncSSERecorder) WriteHeader(code int) {
	r.mu.Lock()
	r.status = code
	r.mu.Unlock()
}

func (r *syncSSERecorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.buf.Write(p)
}

func (r *syncSSERecorder) Flush() {
	select {
	case r.flushed <- struct{}{}:
	default:
	}
}

func (r *syncSSERecorder) waitFor(t *testing.T, substr string) string {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		r.mu.Lock()
		s := r.buf.String()
		r.mu.Unlock()
		if strings.Contains(s, substr) {
			return s
		}
		select {
		case <-r.flushed:
		case <-deadline:
			t.Fatalf("timed out waiting for %q in SSE stream; got:\n%s", substr, s)
		}
	}
}

func TestSSEEvents(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "sse.db")
	db, err := openDB(dbPath)
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	defer db.Close()
	if err := initDB(db); err != nil {
		t.Fatalf("initDB: %v", err)
	}

	broker := newEventBroker()
	srv := &Server{db: db, broker: broker}
	handler := srv.routes(t.TempDir())

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sseReq := httptest.NewRequest(http.MethodGet, "/api/events", nil).WithContext(ctx)
	sseRec := newSyncSSERecorder()

	done := make(chan struct{})
	go func() {
		defer close(done)
		handler.ServeHTTP(sseRec, sseReq)
	}()

	// 1. Initial connection frame & headers
	sseRec.waitFor(t, ": connected\n\n")
	if ct := sseRec.Header().Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("Content-Type = %q, want text/event-stream", ct)
	}

	// 2. Starting a run publishes runs_changed
	rec := doRequest(t, handler, http.MethodPost, "/api/runs/start", `{"name":"SSE Test"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("start run status = %d, want 201", rec.Code)
	}
	sseRec.waitFor(t, "event: runs_changed\n")

	// 3. Posting a reading publishes reading (and duplicate does not emit another)
	payload := `{"timestamp":1765000100,"voltage_v":4.05,"current_ma":350.0}`
	rec = doRequest(t, handler, http.MethodPost, "/api/readings", payload)
	if rec.Code != http.StatusCreated {
		t.Fatalf("post reading status = %d, want 201", rec.Code)
	}
	out := sseRec.waitFor(t, "event: reading\n")
	if !strings.Contains(out, `"voltage_v":4.05`) {
		t.Fatalf("expected reading payload in SSE output, got:\n%s", out)
	}

	rec = doRequest(t, handler, http.MethodPost, "/api/readings", payload)
	if rec.Code != http.StatusCreated {
		t.Fatalf("duplicate reading status = %d, want 201", rec.Code)
	}
	if strings.Count(sseRec.waitFor(t, "event: reading\n"), "event: reading\n") != 1 {
		t.Fatalf("expected duplicate reading NOT to emit a second SSE event")
	}

	// 4. broker.closeAll() closes open SSE handlers immediately for graceful shutdown
	broker.closeAll()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatalf("SSE handler did not exit after broker.closeAll()")
	}
}

func TestDeviceDiagnostics(t *testing.T) {
	handler, _ := newTestHandler(t)

	// Initially offline before any ESP32 heartbeat arrives
	rec := doRequest(t, handler, http.MethodGet, "/api/device", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/device status = %d, want 200", rec.Code)
	}
	initial := decodeJSON[DeviceStatus](t, rec)
	if initial.Online || initial.Metrics != nil {
		t.Fatalf("expected offline with nil metrics initially, got %+v", initial)
	}

	// Even when no run is active (409 Conflict), piggybacked device diagnostics are recorded
	rec = doRequest(t, handler, http.MethodPost, "/api/readings", `{
		"timestamp": 1765000000,
		"voltage_v": 4.12,
		"device": {
			"cpu_pct": 9.5,
			"ram_used_pct": 42.1,
			"heap_free_kb": 173.6,
			"heap_total_kb": 300.0,
			"loop_time_ms": 3.0,
			"rssi_dbm": -51.0,
			"uptime_s": 360
		}
	}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("POST /api/readings without active run status = %d, want 409", rec.Code)
	}

	rec = doRequest(t, handler, http.MethodGet, "/api/device", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/device after heartbeat status = %d, want 200", rec.Code)
	}
	live := decodeJSON[DeviceStatus](t, rec)
	if !live.Online || live.Metrics == nil || live.Metrics.CPUPct == nil || *live.Metrics.CPUPct != 9.5 {
		t.Fatalf("unexpected live device status: %+v", live)
	}
}

func TestFlashlightPowerControl(t *testing.T) {
	var mu sync.Mutex
	var receivedPaths []string

	mockESP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		mu.Lock()
		receivedPaths = append(receivedPaths, r.URL.Path)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer mockESP.Close()

	dbPath := filepath.Join(t.TempDir(), "power.db")
	db, err := openDB(dbPath)
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	defer db.Close()
	if err := initDB(db); err != nil {
		t.Fatalf("initDB: %v", err)
	}

	srv := &Server{
		db:            db,
		broker:        newEventBroker(),
		espBaseURL:    mockESP.URL,
		espHTTPClient: mockESP.Client(),
	}
	defer srv.broker.closeAll()
	handler := srv.routes(t.TempDir())

	// 1. Starting a run automatically triggers /switch/flashlight/turn_on
	rec := doRequest(t, handler, http.MethodPost, "/api/runs/start", `{"name":"MOSFET Auto Test"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("start run status = %d, want 201", rec.Code)
	}

	dev := decodeJSON[DeviceStatus](t, doRequest(t, handler, http.MethodGet, "/api/device", ""))
	if dev.Metrics == nil || dev.Metrics.MosfetOn == nil || !*dev.Metrics.MosfetOn {
		t.Fatalf("expected mosfet_on=true after start run, got %+v", dev.Metrics)
	}

	// 2. Stopping a run automatically triggers /switch/flashlight/turn_off
	rec = doRequest(t, handler, http.MethodPost, "/api/runs/stop", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("stop run status = %d, want 200", rec.Code)
	}

	dev = decodeJSON[DeviceStatus](t, doRequest(t, handler, http.MethodGet, "/api/device", ""))
	if dev.Metrics == nil || dev.Metrics.MosfetOn == nil || *dev.Metrics.MosfetOn {
		t.Fatalf("expected mosfet_on=false after stop run, got %+v", dev.Metrics)
	}

	// 3. Manual /api/device/power controls
	if rec := doRequest(t, handler, http.MethodPost, "/api/device/power", `{"action":"on"}`); rec.Code != http.StatusOK {
		t.Fatalf("manual power on status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if rec := doRequest(t, handler, http.MethodPost, "/api/device/power", `{"action":"toggle"}`); rec.Code != http.StatusOK {
		t.Fatalf("manual power toggle status = %d, want 200", rec.Code)
	}
	if rec := doRequest(t, handler, http.MethodPost, "/api/device/power", `{"action":"invalid"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid power action status = %d, want 400", rec.Code)
	}

	// 4. ESP32-initiated LVP stop stops the active run without calling /turn_off back onto the ESP32
	if rec := doRequest(t, handler, http.MethodPost, "/api/runs/start", `{"name":"LVP Run"}`); rec.Code != http.StatusCreated {
		t.Fatalf("start LVP run status = %d, want 201", rec.Code)
	}
	rec = doRequest(t, handler, http.MethodPost, "/api/runs/stop", `{"reason":"lvp","voltage_v":2.87,"cutoff_v":2.90}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("LVP stop status = %d, want 200", rec.Code)
	}
	lvpStop := decodeJSON[map[string]any](t, rec)
	if lvpStop["stopped_runs"] != float64(1) {
		t.Fatalf("LVP stopped_runs = %v, want 1", lvpStop["stopped_runs"])
	}

	mu.Lock()
	got := append([]string(nil), receivedPaths...)
	mu.Unlock()
	want := []string{
		"/switch/flashlight/turn_on",
		"/switch/flashlight/turn_off",
		"/switch/flashlight/turn_on",
		"/switch/flashlight/toggle",
		"/switch/flashlight/turn_on",
	}
	if len(got) != len(want) {
		t.Fatalf("ESP32 calls = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ESP32 call[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}
