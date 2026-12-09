package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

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

var db *sql.DB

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

func main() {
	var err error
	dsn := "flashlight.db?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(ON)&_pragma=busy_timeout(2000)"
	db, err = sql.Open("sqlite", dsn)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	// Serialize SQLite access through a single connection to avoid lock contention
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(time.Hour)

	if err := db.Ping(); err != nil {
		log.Fatalf("Failed to connect to SQLite: %v", err)
	}

	initDB()

	mux := http.NewServeMux()

	// API routes
	mux.HandleFunc("GET /api/runs", handleListRuns)
	mux.HandleFunc("POST /api/runs/start", handleStartRun)
	mux.HandleFunc("POST /api/runs/stop", handleStopRun)
	mux.HandleFunc("POST /api/readings", handlePostReading)
	mux.HandleFunc("GET /api/runs/{id}/data", handleGetRunData)
	mux.HandleFunc("DELETE /api/runs/{id}", handleDeleteRun)
	mux.HandleFunc("DELETE /api/runs", handleDeleteAllRuns)

	// Serve frontend files from ./static
	mux.Handle("GET /", http.FileServer(http.Dir("./static")))

	srv := &http.Server{
		Addr:              ":8080",
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	logf("Server listening on http://0.0.0.0:8080")
	log.Fatal(srv.ListenAndServe())
}

func initDB() {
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
		log.Fatalf("Failed to initialize DB: %v", err)
	}

	// Safely migrate existing tables that predate capacity/energy columns
	ensureColumn("readings", "capacity_mah", "REAL")
	ensureColumn("readings", "energy_mwh", "REAL")

	// Guarantee idx_readings_run_time is a true UNIQUE index (handles upgrades from older non-unique DBs)
	ensureUniqueReadingsIndex()
}

func ensureColumn(table, column, colType string) {
	rows, err := db.Query(fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		log.Fatalf("Failed to inspect table %s: %v", table, err)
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
			log.Fatalf("Failed to scan table_info for %s: %v", table, err)
		}
		if name == column {
			found = true
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		log.Fatalf("Failed iterating table_info for %s: %v", table, err)
	}
	// Explicitly release the single DB connection before running ALTER TABLE
	rows.Close()

	if found {
		return
	}

	if _, err := db.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table, column, colType)); err != nil {
		log.Fatalf("Failed to add column %s.%s: %v", table, column, err)
	}
	logf("[DB] Migrated table %s: added column %s", table, column)
}

func ensureUniqueReadingsIndex() {
	var indexSQL sql.NullString
	err := db.QueryRow(`
		SELECT sql FROM sqlite_master
		WHERE type = 'index' AND name = 'idx_readings_run_time'`,
	).Scan(&indexSQL)

	if err == nil && indexSQL.Valid && strings.Contains(strings.ToUpper(indexSQL.String), "UNIQUE") {
		return
	}
	if err != nil && err != sql.ErrNoRows {
		log.Fatalf("Failed to inspect index idx_readings_run_time: %v", err)
	}

	tx, err := db.Begin()
	if err != nil {
		log.Fatalf("Failed to start index migration transaction: %v", err)
	}
	defer tx.Rollback()

	// Remove any historical duplicate (run_id, timestamp) rows, keeping the earliest row
	res, err := tx.Exec(`
		DELETE FROM readings
		WHERE id NOT IN (
			SELECT MIN(id) FROM readings GROUP BY run_id, timestamp
		)`)
	if err != nil {
		log.Fatalf("Failed to deduplicate readings: %v", err)
	}
	if removed, _ := res.RowsAffected(); removed > 0 {
		logf("[DB] Removed %d duplicate reading(s) before creating UNIQUE index", removed)
	}

	if _, err := tx.Exec(`DROP INDEX IF EXISTS idx_readings_run_time`); err != nil {
		log.Fatalf("Failed to drop old idx_readings_run_time: %v", err)
	}
	if _, err := tx.Exec(`CREATE UNIQUE INDEX idx_readings_run_time ON readings(run_id, timestamp)`); err != nil {
		log.Fatalf("Failed to create UNIQUE idx_readings_run_time: %v", err)
	}

	if err := tx.Commit(); err != nil {
		log.Fatalf("Failed to commit index migration: %v", err)
	}
	logf("[DB] Verified UNIQUE index idx_readings_run_time on readings(run_id, timestamp)")
}

func writeJSONResponse(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// GET /api/runs
func handleListRuns(w http.ResponseWriter, r *http.Request) {
	rows, err := db.QueryContext(r.Context(), `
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
func handleStartRun(w http.ResponseWriter, r *http.Request) {
	var req Run
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if req.Name == "" {
		req.Name = "Untitled Run"
	}

	now := time.Now().Unix()

	tx, err := db.BeginTx(r.Context(), nil)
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
	writeJSONResponse(w, http.StatusCreated, req)
}

// POST /api/runs/stop
func handleStopRun(w http.ResponseWriter, r *http.Request) {
	now := time.Now().Unix()
	res, err := db.ExecContext(r.Context(), `UPDATE runs SET ended_at = ? WHERE ended_at IS NULL`, now)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	affected, _ := res.RowsAffected()
	logf("[Run] Stopped %d active run(s)", affected)
	writeJSONResponse(w, http.StatusOK, map[string]any{"stopped_runs": affected, "ended_at": now})
}

// POST /api/readings (called by ESP32)
func handlePostReading(w http.ResponseWriter, r *http.Request) {
	var rec Reading
	if err := json.NewDecoder(r.Body).Decode(&rec); err != nil {
		logf("[HTTP] JSON decode error from %s: %v", r.RemoteAddr, err)
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}

	raw_json, _ := json.Marshal(rec)
	// DEBUG: Low raw JSON data before writing to DB
	logf("[HTTP] RAW JSON received: %s", raw_json)

	var activeRunID int64
	err := db.QueryRowContext(r.Context(), `
		SELECT id FROM runs WHERE ended_at IS NULL ORDER BY id DESC LIMIT 1`,
	).Scan(&activeRunID)
	if err == sql.ErrNoRows {
		logf("[HTTP] Rejected reading from %s: no active run", r.RemoteAddr)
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

	res, err := db.ExecContext(r.Context(), `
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
			"status": "duplicate_ignored",
			"run_id": activeRunID,
		})
		return
	}

	logf("[Run %d] V: %s | I: %s | Lux: %s | Temp: %s | Capacity: %s | Engergy: %s",
		activeRunID,
		fmtOpt(rec.VoltageV, "%.3fV"),
		fmtOpt(rec.CurrentMA, "%.2fmA"),
		fmtOpt(rec.Lux, "%.1flx"),
		fmtOpt(rec.TempC, "%.2fC"),
		fmtOpt(rec.CapacityMAh, "%.3fmAh"),
		fmtOpt(rec.EnergyMWh, "%.3fmWh"),
	)

	writeJSONResponse(w, http.StatusCreated, map[string]any{
		"status": "ok",
		"run_id": activeRunID,
	})
}

// GET /api/runs/{id}/data (supports optional ?since=<unix_timestamp>)
func handleGetRunData(w http.ResponseWriter, r *http.Request) {
	runID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid run id")
		return
	}

	var run Run
	err = db.QueryRowContext(r.Context(), `
		SELECT id, name, flashlight, battery, mode_label, ambient_temp_c, started_at, ended_at, notes
		FROM runs WHERE id = ?`, runID).Scan(
		&run.ID, &run.Name, &run.Flashlight, &run.Battery,
		&run.ModeLabel, &run.AmbientTempC, &run.StartedAt, &run.EndedAt, &run.Notes,
	)
	if err == sql.ErrNoRows {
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

	rows, err := db.QueryContext(r.Context(), query, args...)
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
func handleDeleteRun(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid run id")
		return
	}

	tx, err := db.BeginTx(r.Context(), nil)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to start transaction")
		return
	}
	defer tx.Rollback()

	var endedAt sql.NullInt64
	err = tx.QueryRowContext(r.Context(), `SELECT ended_at FROM runs WHERE id = ?`, id).Scan(&endedAt)
	if err == sql.ErrNoRows {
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
	w.WriteHeader(http.StatusNoContent)
}

// DELETE /api/runs
func handleDeleteAllRuns(w http.ResponseWriter, r *http.Request) {
	tx, err := db.BeginTx(r.Context(), nil)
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
	w.WriteHeader(http.StatusNoContent)
}
