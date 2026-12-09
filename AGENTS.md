# AGENTS.md — Flashlight Runtime & Thermal Logger

Concise project instructions for coding agents working in this repository.

## 1. Repository Layout

- `esp32cam/` — PlatformIO (Arduino framework) C++ firmware for an AI-Thinker ESP32-CAM.
  - `include/*.h` + `src/*.cpp` — Modular namespaces: `NetworkManager`, `Sensors`, `HttpService`, `StatusLed`, `ConsoleLogger`, plus shared `TelemetrySnapshot` (`telemetry.h`).
  - `include/secrets.h` — Gitignored local secrets (`WIFI_SSID`, `WIFI_PASS`, `BACKEND_URL`); template lives in `include/secrets.h.example`.
  - `platformio.ini` — Board config, `min_spiffs.csv` partitions, library versions, OTA upload/monitor settings.
- `backend/` — Single-file Go HTTP server (`main.go`) using pure-Go SQLite (`modernc.org/sqlite`, no CGO).
  - `static/` — Zero-build vanilla HTML/CSS/JS + Chart.js dashboard (`index.html`, `css/style.css`, `js/app.js`, `js/chart.js`).
  - `flashlight.db` (`-wal`, `-shm`) — Gitignored SQLite database created at runtime.

## 2. Build, Run & Flash Commands

- **Go backend** (must be run with `backend/` as the working directory because `flashlight.db` and `./static` are relative paths):
  ```bash
  cd backend
  go run .
  ```
  Listens on `http://0.0.0.0:8080`. Run tests (when present) via `go test ./...` inside `backend/`.
- **ESP32 firmware** (from `esp32cam/`):
  ```bash
  pio run               # compile check
  pio run -t upload     # flash (OTA by default via platformio.ini)
  pio device monitor    # 115200 baud serial monitor
  ```

## 3. ESP32-CAM Hardware & Firmware Rules

- **No SD card or camera:** The AI-Thinker ESP32-CAM is used purely as an ESP32 MCU. **Never initialize `SD_MMC` or camera drivers**, as they conflict with sensor GPIOs.
- **Pinout & sensor bus:**
  - I2C (`100 kHz`): `PIN_I2C_SDA = GPIO14`, `PIN_I2C_SCL = GPIO15`
    - `INA226` at `0x40` (bus voltage & current; stock `R100` `0.100 Ω` shunt caps measurement at `~0.79 A` / `~82 mV` drop — keep `SHUNT_OHM` and `MAX_CURRENT_A` consistent).
    - `BH1750` at `0x23` (`CONTINUOUS_HIGH_RES_MODE_2`, 0.5 lx resolution).
  - 1-Wire: `PIN_DS18B20 = GPIO2` (async non-blocking conversions). **Caution:** `GPIO2` is an ESP32-CAM boot-strapping pin (must not be pulled HIGH incorrectly during serial download mode); account for this when flashing over UART or modifying pull-ups.
  - Status LED: `PIN_RED_LED = GPIO33` (active-LOW; handles both boot blink signaling via `StatusLed::blink()` and non-blocking runtime heartbeat). Do not use the white flash LED (`GPIO4`) so firmware stays portable across ESP32 boards.
- **Non-blocking `loop()`:** Do not add `delay()` inside `loop()`. Keep `NetworkManager::update()` (`ArduinoOTA.handle()`), `Sensors::update()` (50 ms INA226 coulomb integration + async DS18B20), `HttpService::processQueue()`, and `StatusLed::update()` responsive.
- **HTTP timeouts & OTA:** Keep HTTP client timeouts short so backend outages do not stall `loop()` or break OTA/integration. Preserve `board_build.partitions = min_spiffs.csv` in `esp32cam/platformio.ini` so OTA updates fit.

## 4. ESP32 ↔ Go Backend API Contract

- **Telemetry ingest (`POST /api/readings`):**
  ```json
  {
    "timestamp": 1765000000,
    "lux": 123.5,
    "temp_c": 38.2,
    "voltage_v": 3.912,
    "current_ma": 450.12,
    "capacity_mah": 12.345,
    "energy_mwh": 48.912
  }
  ```
  - `timestamp` is Unix epoch seconds from NTP on the ESP32; sending `0` (when NTP is unsynced) triggers the backend to fall back to `time.Now().Unix()`.
  - All sensor fields are nullable (`null` when the sensor reading is unavailable).
- **Status code semantics:**
  - `201 Created`: Returned on both new inserts (`"status": "ok"`) **and** duplicate `(run_id, timestamp)` hits (`"status": "duplicate_ignored"`) so the ESP32 dequeues duplicates instead of retrying forever.
  - `409 Conflict`: Returned when no run is currently active (`runs.ended_at IS NULL`).
- **Other backend routes:** `GET /api/runs`, `POST /api/runs/start` (auto-closes any prior active run), `POST /api/runs/stop`, `GET /api/runs/{id}/data[?since=<unix_ts>]`, `DELETE /api/runs/{id}`, `DELETE /api/runs`, and `GET /` (serves `./static`).

## 5. Backend, SQLite & Frontend Conventions

- **SQLite single-connection pool:** `backend/main.go` uses `modernc.org/sqlite` (WAL mode, `foreign_keys=ON`) with `db.SetMaxOpenConns(1)` to avoid lock contention. Always call `rows.Close()` before issuing another query or DDL statement on `db` (see `ensureColumn`).
- **Idempotent schema migrations:** Any schema change must be safely migrated on startup inside `initDB()` without breaking existing `flashlight.db` files.
- **Run deletion guards:** Active runs (`ended_at IS NULL`) must not be deleted (`409 Conflict`).
- **Go routing:** Uses Go 1.22+ `http.ServeMux` method/path patterns (`"GET /api/runs/{id}/data"`).
- **Frontend (`backend/static/`):** Keep zero-build vanilla HTML/CSS/JS with relative `baseURL = ''` (works over localhost, LAN, or Tailscale). Preserve Chart.js performance settings (`parsing: false`, `normalized: true`, `animation: false`) for multi-hour 1 Hz runs.

## 6. Secrets & Git Safety

- **Never commit** `esp32cam/include/secrets.h`, `*.db*`, or `.pio/` artifacts.
- Never hardcode Wi-Fi credentials, passwords, or private tokens in tracked files.
- If a new secret/config macro is added to `secrets.h`, document a placeholder for it in `esp32cam/include/secrets.h.example` and `README.MD`.
