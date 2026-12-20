package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	_ "modernc.org/sqlite"
)

const (
	maxJSONBodyBytes      int64 = 64 << 10 // 64 KiB
	maxSSEClients               = 32
	sseClientBufSize            = 32
	deviceOnlineTTLSeconds      = 10
	idleRejectLogInterval int64 = 30
)

type sseEvent struct {
	Name string
	Data []byte
}

// eventBroker fans out live telemetry and run lifecycle events to SSE browser clients.
// All publishes are strictly non-blocking so slow/stalled browsers never delay ESP32 ingestion or SQLite.
type eventBroker struct {
	mu      sync.RWMutex
	clients map[chan sseEvent]struct{}
	closed  bool
}

func newEventBroker() *eventBroker {
	return &eventBroker{
		clients: make(map[chan sseEvent]struct{}),
	}
}

func (b *eventBroker) subscribe() (<-chan sseEvent, func(), bool) {
	if b == nil {
		return nil, nil, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.closed || len(b.clients) >= maxSSEClients {
		return nil, nil, false
	}

	ch := make(chan sseEvent, sseClientBufSize)
	b.clients[ch] = struct{}{}
	unsubscribe := func() {
		b.mu.Lock()
		delete(b.clients, ch)
		b.mu.Unlock()
	}
	return ch, unsubscribe, true
}

func (b *eventBroker) publish(name string, payload any) {
	if b == nil {
		return
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	evt := sseEvent{Name: name, Data: data}

	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.closed {
		return
	}
	for ch := range b.clients {
		select {
		case ch <- evt:
		default:
			// Drop event for stalled client rather than blocking the sender
		}
	}
}

func (b *eventBroker) closeAll() {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	for ch := range b.clients {
		delete(b.clients, ch)
		close(ch)
	}
}

type Config struct {
	Addr      string
	DBPath    string
	StaticDir string
	ESPURL    string
}

type Run struct {
	ID           int64    `json:"id"`
	Name         string   `json:"name"`
	Flashlight   string   `json:"flashlight"`
	Battery      string   `json:"battery"`
	ModeLabel    string   `json:"mode_label"`
	AmbientTempC *float64 `json:"ambient_temp_c"`
	StartedAt    int64    `json:"started_at"`
	EndedAt      *int64   `json:"ended_at"`
	Notes        string   `json:"notes"`
}

type Reading struct {
	Timestamp   int64    `json:"timestamp"`
	Lux         *float64 `json:"lux"`
	TempC       *float64 `json:"temp_c"`
	VoltageV    *float64 `json:"voltage_v"`
	CurrentMA   *float64 `json:"current_ma"`
	CapacityMAh *float64 `json:"capacity_mah"`
	EnergyMWh   *float64 `json:"energy_mwh"`
}

type DeviceTelemetry struct {
	CPUPct        *float64 `json:"cpu_pct"`
	RAMUsedPct    *float64 `json:"ram_used_pct"`
	HeapFreeKB    *float64 `json:"heap_free_kb"`
	HeapTotalKB   *float64 `json:"heap_total_kb"`
	HeapMinFreeKB *float64 `json:"heap_min_free_kb"`
	LoopTimeMS    *float64 `json:"loop_time_ms"`
	RSSIDBm       *float64 `json:"rssi_dbm"`
	UptimeS       *int64   `json:"uptime_s"`
	MosfetOn      *bool    `json:"mosfet_on"`
}

type DeviceStatus struct {
	Online   bool             `json:"online"`
	LastSeen int64            `json:"last_seen"`
	IP       string           `json:"ip"`
	Metrics  *DeviceTelemetry `json:"metrics"`
}

type readingIngestRequest struct {
	Reading
	Device *DeviceTelemetry `json:"device,omitempty"`
}

type Server struct {
	db                *sql.DB
	broker            *eventBroker
	espBaseURL        string
	espHTTPClient     *http.Client
	deviceMu          sync.RWMutex
	deviceLastSeen    int64
	deviceIP          string
	deviceMetrics     *DeviceTelemetry
	lastIdleRejectLog int64
}

func logf(format string, args ...any) {
	ts := time.Now().Format("2006/01/02 15:04:05.000")
	fmt.Printf("%s %s\n", ts, fmt.Sprintf(format, args...))
}

func fmtOpt(val *float64, format string) string {
	if val == nil {
		return "null"
	}
	return fmt.Sprintf(format, *val)
}

// loadConfig resolves settings with precedence: CLI flag > environment variable > default.
func loadConfig(args []string, getenv func(string) string) (Config, error) {
	envOrDefault := func(key, fallback string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return fallback
	}

	fs := flag.NewFlagSet("flashlight-logger", flag.ContinueOnError)
	addr := fs.String("addr", envOrDefault("FLOG_ADDR", ":8080"), "HTTP listen address (env: FLOG_ADDR)")
	dbPath := fs.String("db", envOrDefault("FLOG_DB", "flashlight.db"), "SQLite database path (env: FLOG_DB)")
	staticDir := fs.String("static", envOrDefault("FLOG_STATIC", "./static"), "Static frontend directory (env: FLOG_STATIC)")
	espURL := fs.String("esp-url", envOrDefault("FLOG_ESP_URL", ""), "Optional ESP32 base URL override, e.g. http://192.168.1.9 (env: FLOG_ESP_URL)")

	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}

	return Config{
		Addr:      *addr,
		DBPath:    *dbPath,
		StaticDir: *staticDir,
		ESPURL:    strings.TrimSpace(*espURL),
	}, nil
}

func openDB(dbPath string) (*sql.DB, error) {
	dsn := filepath.ToSlash(dbPath) + "?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(ON)&_pragma=busy_timeout(2000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}

	// Serialize SQLite access through a single connection to avoid lock contention
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(time.Hour)

	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("ping sqlite: %w", err)
	}

	return db, nil
}

func main() {
	cfg, err := loadConfig(os.Args[1:], os.Getenv)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		log.Fatalf("Invalid configuration: %v", err)
	}

	db, err := openDB(cfg.DBPath)
	if err != nil {
		log.Fatalf("Failed to connect to SQLite: %v", err)
	}
	defer db.Close()

	if err := initDB(db); err != nil {
		log.Fatalf("Failed to initialize DB: %v", err)
	}

	if info, err := os.Stat(cfg.StaticDir); err != nil || !info.IsDir() {
		logf("[WARN] Static directory %q not found; frontend assets will return 404", cfg.StaticDir)
	}

	server := &Server{
		db:            db,
		broker:        newEventBroker(),
		espBaseURL:    cfg.ESPURL,
		espHTTPClient: &http.Client{Timeout: 1200 * time.Millisecond},
	}
	httpSrv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           server.routes(cfg.StaticDir),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		logf("Server listening on %s (db=%s, static=%s)", cfg.Addr, cfg.DBPath, cfg.StaticDir)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		if err != nil {
			log.Fatalf("HTTP server error: %v", err)
		}
	case <-ctx.Done():
		logf("Shutdown signal received; stopping HTTP server...")
		// Close open SSE streams immediately so httpSrv.Shutdown doesn't wait for browser tabs
		server.broker.closeAll()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := httpSrv.Shutdown(shutdownCtx); err != nil {
			logf("[WARN] Graceful HTTP shutdown error: %v", err)
		}
		logf("Server stopped cleanly.")
	}
}

func (s *Server) routes(staticDir string) http.Handler {
	mux := http.NewServeMux()

	// API routes
	mux.HandleFunc("GET /api/events", s.handleEvents)
	mux.HandleFunc("GET /api/device", s.handleGetDevice)
	mux.HandleFunc("POST /api/device/power", s.handleDevicePower)
	mux.HandleFunc("GET /api/runs", s.handleListRuns)
	mux.HandleFunc("POST /api/runs/start", s.handleStartRun)
	mux.HandleFunc("POST /api/runs/stop", s.handleStopRun)
	mux.HandleFunc("POST /api/readings", s.handlePostReading)
	mux.HandleFunc("GET /api/runs/{id}/data", s.handleGetRunData)
	mux.HandleFunc("DELETE /api/runs/{id}", s.handleDeleteRun)
	mux.HandleFunc("DELETE /api/runs", s.handleDeleteAllRuns)

	// Serve frontend files from staticDir
	mux.Handle("GET /", http.FileServer(http.Dir(staticDir)))

	return mux
}

func initDB(db *sql.DB) error {
	schema := `
	PRAGMA journal_mode=WAL;
	PRAGMA foreign_keys=ON;

	CREATE TABLE IF NOT EXISTS runs (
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

	CREATE TABLE IF NOT EXISTS readings (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		run_id INTEGER NOT NULL,
		timestamp INTEGER NOT NULL,
		lux REAL,
		temp_c REAL,
		voltage_v REAL,
		current_ma REAL,
		capacity_mah REAL,
		energy_mwh REAL,
		FOREIGN KEY (run_id) REFERENCES runs(id) ON DELETE CASCADE
	);
	`
	if _, err := db.Exec(schema); err != nil {
		return fmt.Errorf("create schema: %w", err)
	}

	// Safely migrate existing tables that predate capacity/energy columns
	if err := ensureColumn(db, "readings", "capacity_mah", "REAL"); err != nil {
		return err
	}
	if err := ensureColumn(db, "readings", "energy_mwh", "REAL"); err != nil {
		return err
	}

	// Guarantee idx_readings_run_time is a true UNIQUE index (handles upgrades from older non-unique DBs)
	if err := ensureUniqueReadingsIndex(db); err != nil {
		return err
	}

	return nil
}

func ensureColumn(db *sql.DB, table, column, colType string) error {
	rows, err := db.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return fmt.Errorf("inspect table %s: %w", table, err)
	}

	found := false
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dfltValue sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dfltValue, &pk); err != nil {
			rows.Close()
			return fmt.Errorf("scan table_info for %s: %w", table, err)
		}
		if name == column {
			found = true
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("iterate table_info for %s: %w", table, err)
	}
	// Explicitly release the single DB connection before running ALTER TABLE
	rows.Close()

	if found {
		return nil
	}

	if _, err := db.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table, column, colType)); err != nil {
		return fmt.Errorf("add column %s.%s: %w", table, column, err)
	}
	logf("[DB] Migrated table %s: added column %s", table, column)
	return nil
}

func ensureUniqueReadingsIndex(db *sql.DB) error {
	var indexSQL sql.NullString
	err := db.QueryRow(`
		SELECT sql FROM sqlite_master
		WHERE type = 'index' AND name = 'idx_readings_run_time'`,
	).Scan(&indexSQL)

	if err == nil && indexSQL.Valid && strings.Contains(strings.ToUpper(indexSQL.String), "UNIQUE") {
		return nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("inspect index idx_readings_run_time: %w", err)
	}

	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("start index migration tx: %w", err)
	}
	defer tx.Rollback()

	// Remove any historical duplicate (run_id, timestamp) rows, keeping the earliest row
	res, err := tx.Exec(`
		DELETE FROM readings
		WHERE id NOT IN (
			SELECT MIN(id) FROM readings GROUP BY run_id, timestamp
		)`)
	if err != nil {
		return fmt.Errorf("deduplicate readings: %w", err)
	}
	if removed, _ := res.RowsAffected(); removed > 0 {
		logf("[DB] Removed %d duplicate reading(s) before creating UNIQUE index", removed)
	}

	if _, err := tx.Exec(`DROP INDEX IF EXISTS idx_readings_run_time`); err != nil {
		return fmt.Errorf("drop old idx_readings_run_time: %w", err)
	}
	if _, err := tx.Exec(`CREATE UNIQUE INDEX idx_readings_run_time ON readings(run_id, timestamp)`); err != nil {
		return fmt.Errorf("create UNIQUE idx_readings_run_time: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit index migration: %w", err)
	}
	logf("[DB] Verified UNIQUE index idx_readings_run_time on readings(run_id, timestamp)")
	return nil
}

func writeJSONResponse(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// GET /api/events (Server-Sent Events stream for live dashboard updates; never touches SQLite)
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	ch, unsubscribe, ok := s.broker.subscribe()
	if !ok {
		writeJSONError(w, http.StatusServiceUnavailable, "event stream unavailable")
		return
	}
	defer unsubscribe()

	// Disable the server's 15s WriteTimeout for this long-lived SSE connection
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	if _, err := fmt.Fprint(w, ": connected\n\n"); err != nil {
		return
	}
	flusher.Flush()

	keepalive := time.NewTicker(25 * time.Second)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case evt, open := <-ch:
			if !open {
				return
			}
			if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", evt.Name, evt.Data); err != nil {
				return
			}
			flusher.Flush()
		case <-keepalive.C:
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any, allowEmpty bool) (int, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	err := json.NewDecoder(r.Body).Decode(dst)
	if err == nil {
		return 0, nil
	}
	if allowEmpty && errors.Is(err, io.EOF) {
		return 0, nil
	}
	var maxBytesErr *http.MaxBytesError
	if errors.As(err, &maxBytesErr) {
		return http.StatusRequestEntityTooLarge, errors.New("request body too large")
	}
	return http.StatusBadRequest, errors.New("invalid JSON")
}

// GET /api/runs
func (s *Server) handleListRuns(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.QueryContext(r.Context(), `
		SELECT id, name, flashlight, battery, mode_label, ambient_temp_c, started_at, ended_at, notes
		FROM runs ORDER BY started_at DESC`)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	runs := []Run{}
	for rows.Next() {
		var run Run
		if err := rows.Scan(
			&run.ID, &run.Name, &run.Flashlight, &run.Battery,
			&run.ModeLabel, &run.AmbientTempC, &run.StartedAt, &run.EndedAt, &run.Notes,
		); err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		runs = append(runs, run)
	}
	if err := rows.Err(); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSONResponse(w, http.StatusOK, runs)
}

// POST /api/runs/start
func (s *Server) handleStartRun(w http.ResponseWriter, r *http.Request) {
	var req Run
	if status, err := decodeJSONBody(w, r, &req, true); err != nil {
		writeJSONError(w, status, err.Error())
		return
	}
	if req.Name == "" {
		req.Name = "Untitled Run"
	}

	now := time.Now().Unix()

	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to start transaction")
		return
	}
	defer tx.Rollback()

	// Close any currently active run so only one run is active at a time
	if _, err := tx.ExecContext(r.Context(), `UPDATE runs SET ended_at = ? WHERE ended_at IS NULL`, now); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	res, err := tx.ExecContext(r.Context(), `
		INSERT INTO runs (name, flashlight, battery, mode_label, ambient_temp_c, started_at, notes)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		req.Name, req.Flashlight, req.Battery, req.ModeLabel, req.AmbientTempC, now, req.Notes,
	)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	if err := tx.Commit(); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to commit run start")
		return
	}

	req.ID, _ = res.LastInsertId()
	req.StartedAt = now
	logf("[Run %d] Started: %s (%s / %s)", req.ID, req.Name, req.Flashlight, req.ModeLabel)
	if s.espHTTPClient != nil {
		if err := s.controlFlashlightSwitch(r.Context(), "turn_on"); err != nil {
			logf("[ESP32] Auto power-on skipped/failed: %v", err)
		} else {
			logf("[ESP32] Flashlight MOSFET switched ON for Run #%d", req.ID)
		}
	}
	s.broker.publish("runs_changed", map[string]any{"action": "started", "run_id": req.ID})
	writeJSONResponse(w, http.StatusCreated, req)
}

// POST /api/runs/stop
func (s *Server) handleStopRun(w http.ResponseWriter, r *http.Request) {
	var stopReq struct {
		Reason   string   `json:"reason"`
		VoltageV *float64 `json:"voltage_v"`
		CutoffV  *float64 `json:"cutoff_v"`
	}
	if status, err := decodeJSONBody(w, r, &stopReq, true); err != nil {
		writeJSONError(w, status, err.Error())
		return
	}

	now := time.Now().Unix()
	res, err := s.db.ExecContext(r.Context(), `UPDATE runs SET ended_at = ? WHERE ended_at IS NULL`, now)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	affected, _ := res.RowsAffected()
	reason := strings.TrimSpace(stopReq.Reason)
	if reason != "" {
		logf("[Run] Auto-stopped %d active run(s) (reason=%s, voltage=%s, cutoff=%s)",
			affected, reason, fmtOpt(stopReq.VoltageV, "%.3fV"), fmtOpt(stopReq.CutoffV, "%.2fV"))
	} else {
		logf("[Run] Stopped %d active run(s)", affected)
	}

	// Skip redundant outbound /turn_off when ESP32 itself initiated an LVP cutoff (it already cut MOSFET locally)
	if s.espHTTPClient != nil && reason != "lvp" {
		if err := s.controlFlashlightSwitch(r.Context(), "turn_off"); err != nil {
			logf("[ESP32] Auto power-off skipped/failed: %v", err)
		} else {
			logf("[ESP32] Flashlight MOSFET switched OFF")
		}
	}
	if affected > 0 {
		evt := map[string]any{"action": "stopped"}
		if reason != "" {
			evt["reason"] = reason
			if stopReq.VoltageV != nil {
				evt["voltage_v"] = *stopReq.VoltageV
			}
			if stopReq.CutoffV != nil {
				evt["cutoff_v"] = *stopReq.CutoffV
			}
		}
		s.broker.publish("runs_changed", evt)
	}
	writeJSONResponse(w, http.StatusOK, map[string]any{"stopped_runs": affected, "ended_at": now})
}

func (s *Server) resolveESPBaseURL() string {
	if s.espBaseURL != "" {
		return strings.TrimRight(s.espBaseURL, "/")
	}
	s.deviceMu.RLock()
	ip := s.deviceIP
	s.deviceMu.RUnlock()
	if ip == "" {
		return ""
	}
	if strings.Contains(ip, ":") && !strings.HasPrefix(ip, "[") {
		return "http://[" + ip + "]"
	}
	return "http://" + ip
}

func (s *Server) controlFlashlightSwitch(ctx context.Context, switchAction string) error {
	if s.espHTTPClient == nil {
		return errors.New("ESP32 HTTP client not enabled")
	}
	baseURL := s.resolveESPBaseURL()
	if baseURL == "" {
		return errors.New("ESP32 IP unknown; wait for ESP32 heartbeat or set FLOG_ESP_URL")
	}

	targetURL := fmt.Sprintf("%s/switch/flashlight/%s", baseURL, switchAction)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, nil)
	if err != nil {
		return err
	}
	resp, err := s.espHTTPClient.Do(req)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("ESP32 returned HTTP %d", resp.StatusCode)
	}

	// Optimistically update in-memory MOSFET state & notify connected browsers via SSE
	now := time.Now().Unix()
	s.deviceMu.Lock()
	if s.deviceMetrics == nil {
		s.deviceMetrics = &DeviceTelemetry{}
	} else {
		copied := *s.deviceMetrics
		s.deviceMetrics = &copied
	}
	switch switchAction {
	case "turn_on":
		v := true
		s.deviceMetrics.MosfetOn = &v
	case "turn_off":
		v := false
		s.deviceMetrics.MosfetOn = &v
	case "toggle":
		if s.deviceMetrics.MosfetOn != nil {
			v := !*s.deviceMetrics.MosfetOn
			s.deviceMetrics.MosfetOn = &v
		}
	}
	snapshot := DeviceStatus{
		Online:   s.deviceLastSeen > 0 && (now-s.deviceLastSeen) <= deviceOnlineTTLSeconds,
		LastSeen: s.deviceLastSeen,
		IP:       s.deviceIP,
		Metrics:  s.deviceMetrics,
	}
	s.deviceMu.Unlock()

	s.broker.publish("device", snapshot)
	return nil
}

// POST /api/device/power (manual MOSFET bench switch control: {"action": "on" | "off" | "toggle"})
func (s *Server) handleDevicePower(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Action string `json:"action"`
	}
	if status, err := decodeJSONBody(w, r, &req, true); err != nil {
		writeJSONError(w, status, err.Error())
		return
	}

	var switchAction string
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "on", "turn_on":
		switchAction = "turn_on"
	case "off", "turn_off":
		switchAction = "turn_off"
	case "", "toggle":
		switchAction = "toggle"
	default:
		writeJSONError(w, http.StatusBadRequest, "action must be 'on', 'off', or 'toggle'")
		return
	}

	if err := s.controlFlashlightSwitch(r.Context(), switchAction); err != nil {
		logf("[ESP32] Manual power %s failed: %v", switchAction, err)
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}

	logf("[ESP32] Manual power action executed: %s", switchAction)
	writeJSONResponse(w, http.StatusOK, map[string]any{"status": "ok", "action": switchAction})
}

func (s *Server) recordDeviceHeartbeat(remoteAddr string, metrics *DeviceTelemetry) {
	ip := remoteAddr
	if host, _, err := net.SplitHostPort(remoteAddr); err == nil && host != "" {
		ip = host
	}
	now := time.Now().Unix()

	s.deviceMu.Lock()
	s.deviceLastSeen = now
	s.deviceIP = ip
	if metrics != nil {
		copied := *metrics
		s.deviceMetrics = &copied
	}
	snapshot := DeviceStatus{
		Online:   true,
		LastSeen: s.deviceLastSeen,
		IP:       s.deviceIP,
		Metrics:  s.deviceMetrics,
	}
	s.deviceMu.Unlock()

	s.broker.publish("device", snapshot)
}

// GET /api/device (returns latest in-memory ESP32 self-diagnostics without touching SQLite)
func (s *Server) handleGetDevice(w http.ResponseWriter, r *http.Request) {
	now := time.Now().Unix()

	s.deviceMu.RLock()
	status := DeviceStatus{
		Online:   s.deviceLastSeen > 0 && (now-s.deviceLastSeen) <= deviceOnlineTTLSeconds,
		LastSeen: s.deviceLastSeen,
		IP:       s.deviceIP,
		Metrics:  s.deviceMetrics,
	}
	s.deviceMu.RUnlock()

	writeJSONResponse(w, http.StatusOK, status)
}

// POST /api/readings (called by ESP32)
func (s *Server) handlePostReading(w http.ResponseWriter, r *http.Request) {
	var payload readingIngestRequest
	if status, err := decodeJSONBody(w, r, &payload, false); err != nil {
		logf("[HTTP] JSON decode error from %s: %v", r.RemoteAddr, err)
		writeJSONError(w, status, err.Error())
		return
	}
	rec := payload.Reading

	// Update in-memory ESP32 diagnostics & notify SSE clients even when no run is active (409)
	s.recordDeviceHeartbeat(r.RemoteAddr, payload.Device)

	var activeRunID int64
	var activeRunStartedAt int64
	err := s.db.QueryRowContext(r.Context(), `
		SELECT id, started_at FROM runs WHERE ended_at IS NULL ORDER BY id DESC LIMIT 1`,
	).Scan(&activeRunID, &activeRunStartedAt)
	if errors.Is(err, sql.ErrNoRows) {
		now := time.Now().Unix()
		s.deviceMu.Lock()
		shouldLog := (now - s.lastIdleRejectLog) >= idleRejectLogInterval
		if shouldLog {
			s.lastIdleRejectLog = now
		}
		s.deviceMu.Unlock()
		if shouldLog {
			logf("[HTTP] Rejected reading from %s: no active run (throttled to 1 log / %ds)", r.RemoteAddr, idleRejectLogInterval)
		}
		writeJSONError(w, http.StatusConflict, "no active run; start a run before logging readings")
		return
	} else if err != nil {
		logf("[DB ERROR] Active run lookup failed: %v", err)
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// Fallback to server time if ESP32 didn't send a valid timestamp
	if rec.Timestamp <= 0 {
		rec.Timestamp = time.Now().Unix()
	}

	res, err := s.db.ExecContext(r.Context(), `
		INSERT INTO readings (run_id, timestamp, lux, temp_c, voltage_v, current_ma, capacity_mah, energy_mwh)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(run_id, timestamp) DO NOTHING`,
		activeRunID, rec.Timestamp, rec.Lux, rec.TempC, rec.VoltageV, rec.CurrentMA, rec.CapacityMAh, rec.EnergyMWh,
	)
	if err != nil {
		logf("[DB ERROR] Insert failed for Run %d: %v", activeRunID, err)
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	rowsAffected, _ := res.RowsAffected()
	if rowsAffected == 0 {
		logf("[Run %d] Skipped duplicate reading (ts: %d)", activeRunID, rec.Timestamp)
		// Return 201 Created so strict ESP32 HTTP clients dequeue the duplicate instead of retrying forever
		writeJSONResponse(w, http.StatusCreated, map[string]any{
			"status":         "duplicate_ignored",
			"run_id":         activeRunID,
			"run_started_at": activeRunStartedAt,
		})
		return
	}

	logf("[Run %d] V: %s | I: %s | Lux: %s | Temp: %s | Capacity: %s | Energy: %s",
		activeRunID,
		fmtOpt(rec.VoltageV, "%.3fV"),
		fmtOpt(rec.CurrentMA, "%.2fmA"),
		fmtOpt(rec.Lux, "%.1flx"),
		fmtOpt(rec.TempC, "%.2fC"),
		fmtOpt(rec.CapacityMAh, "%.3fmAh"),
		fmtOpt(rec.EnergyMWh, "%.3fmWh"),
	)

	s.broker.publish("reading", map[string]any{
		"run_id":  activeRunID,
		"reading": rec,
	})

	writeJSONResponse(w, http.StatusCreated, map[string]any{
		"status":         "ok",
		"run_id":         activeRunID,
		"run_started_at": activeRunStartedAt,
	})
}

// GET /api/runs/{id}/data (supports optional ?since=<unix_timestamp>)
func (s *Server) handleGetRunData(w http.ResponseWriter, r *http.Request) {
	runID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || runID <= 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid run id")
		return
	}

	var run Run
	err = s.db.QueryRowContext(r.Context(), `
		SELECT id, name, flashlight, battery, mode_label, ambient_temp_c, started_at, ended_at, notes
		FROM runs WHERE id = ?`, runID).Scan(
		&run.ID, &run.Name, &run.Flashlight, &run.Battery,
		&run.ModeLabel, &run.AmbientTempC, &run.StartedAt, &run.EndedAt, &run.Notes,
	)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSONError(w, http.StatusNotFound, "run not found")
		return
	} else if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	query := `
		SELECT timestamp, lux, temp_c, voltage_v, current_ma, capacity_mah, energy_mwh
		FROM readings WHERE run_id = ?`
	args := []any{runID}

	if sinceStr := r.URL.Query().Get("since"); sinceStr != "" {
		since, err := strconv.ParseInt(sinceStr, 10, 64)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid since parameter")
			return
		}
		query += ` AND timestamp > ?`
		args = append(args, since)
	}
	query += ` ORDER BY timestamp ASC`

	rows, err := s.db.QueryContext(r.Context(), query, args...)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()

	readings := []Reading{}
	for rows.Next() {
		var rec Reading
		if err := rows.Scan(
			&rec.Timestamp, &rec.Lux, &rec.TempC, &rec.VoltageV,
			&rec.CurrentMA, &rec.CapacityMAh, &rec.EnergyMWh,
		); err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		readings = append(readings, rec)
	}
	if err := rows.Err(); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSONResponse(w, http.StatusOK, map[string]any{
		"run":      run,
		"readings": readings,
	})
}

// DELETE /api/runs/{id}
func (s *Server) handleDeleteRun(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid run id")
		return
	}

	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to start transaction")
		return
	}
	defer tx.Rollback()

	var endedAt sql.NullInt64
	err = tx.QueryRowContext(r.Context(), `SELECT ended_at FROM runs WHERE id = ?`, id).Scan(&endedAt)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSONError(w, http.StatusNotFound, "run not found")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to check run status")
		return
	}
	if !endedAt.Valid {
		writeJSONError(w, http.StatusConflict, "cannot delete an active run; stop the run first")
		return
	}

	if _, err := tx.ExecContext(r.Context(), `DELETE FROM readings WHERE run_id = ?`, id); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to delete run readings")
		return
	}

	if _, err := tx.ExecContext(r.Context(), `DELETE FROM runs WHERE id = ?`, id); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to delete run")
		return
	}

	if err := tx.Commit(); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to commit deletion")
		return
	}

	logf("[Run %d] Deleted", id)
	s.broker.publish("runs_changed", map[string]any{"action": "deleted", "run_id": id})
	w.WriteHeader(http.StatusNoContent)
}

// DELETE /api/runs
func (s *Server) handleDeleteAllRuns(w http.ResponseWriter, r *http.Request) {
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to start transaction")
		return
	}
	defer tx.Rollback()

	var activeCount int
	if err := tx.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM runs WHERE ended_at IS NULL`).Scan(&activeCount); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to check active runs")
		return
	}
	if activeCount > 0 {
		writeJSONError(w, http.StatusConflict, "cannot delete runs while a run is active; stop the run first")
		return
	}

	if _, err := tx.ExecContext(r.Context(), `DELETE FROM readings`); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to clear readings")
		return
	}
	if _, err := tx.ExecContext(r.Context(), `DELETE FROM runs`); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to clear runs")
		return
	}
	if _, err := tx.ExecContext(r.Context(), `DELETE FROM sqlite_sequence WHERE name IN ('readings', 'runs')`); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to reset sequence")
		return
	}

	if err := tx.Commit(); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to commit clear")
		return
	}

	logf("[Run] Deleted all runs and readings")
	s.broker.publish("runs_changed", map[string]any{"action": "deleted_all"})
	w.WriteHeader(http.StatusNoContent)
}
