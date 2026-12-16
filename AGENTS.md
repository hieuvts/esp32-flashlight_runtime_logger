# AGENTS.md — Flashlight Runtime & Thermal Logger

Concise project instructions for coding agents working in this repository.

## 1. Repository Layout

- `firmware/` — PlatformIO (Arduino framework) C++ firmware for a **DOIT ESP32 DevKit V1 (`ESP32-WROOM-32`)** *(migrated from an earlier AI-Thinker ESP32-CAM setup)*.
  - `include/*.h` + `src/*.cpp` — Modular namespaces: `NetworkManager`, `Sensors`, `HttpService`, `StatusLed`, `ConsoleLogger`, plus shared `TelemetrySnapshot` (`telemetry.h`).
  - `include/secrets.h` — Gitignored local secrets (`WIFI_SSID`, `WIFI_PASS`, `BACKEND_URL`); template lives in `include/secrets.h.example`.
  - `platformio.ini` — Board config (`board = esp32dev`), `min_spiffs.csv` partitions, library versions, upload/monitor settings.
- `backend/` — Single-file Go HTTP server (`main.go`) using pure-Go SQLite (`modernc.org/sqlite`, no CGO) + `main_test.go` unit tests.
  - `static/` — Zero-build vanilla HTML/CSS/JS + Chart.js dashboard (`index.html`, `css/style.css`, `js/app.js`, `js/chart.js`) with live SSE updates and Run Start/Stop/Delete controls.
  - `scripts/sim_esp32/` — Standalone Go CLI simulator for streaming synthetic ESP32 telemetry during UI/backend testing.
  - `flashlight.db` (`-wal`, `-shm`) — Gitignored SQLite database created at runtime.

## 2. Build, Run & Flash Commands

- **Go backend** (run with `backend/` as the working directory so default `./flashlight.db` and `./static` paths resolve; also configurable via `-addr`/`FLOG_ADDR`, `-db`/`FLOG_DB`, `-static`/`FLOG_STATIC`):
  ```bash
  cd backend
  go run .
  ```
  Listens on `http://0.0.0.0:8080`. Run tests via `go test ./...` inside `backend/`.
- **ESP32 firmware** (from `firmware/`):
  ```bash
  pio run               # compile check
  pio run -t upload     # flash (UART by default; espota once OTA IP is configured)
  pio device monitor    # 115200 baud serial monitor
  ```

## 3. ESP32-WROOM-32 (DOIT DevKit V1) Hardware & Firmware Rules

- **Board & power:**
  - DOIT ESP32 DevKit V1 (`ESP32-WROOM-32`, Micro-USB, `EN` and `BOOT` buttons, `VIN` ~5 V rail and `3V3` regulated rail).
  - **All ESP32 GPIOs are strictly 3.3 V logic (not 5 V tolerant).** Power sensors from `3V3` or level-shift any 5 V data lines.
  - **Current board flashing quirk:** This specific board currently runs ESPHome firmware with working Wi-Fi and OTA flashing, whereas wired UART flashing via an external CH340 adapter (tested on `TX0/RX0` and `TX2/RX2`, powered via both `VIN` 5 V and `3V3`) has not worked. Keep `ArduinoOTA` working reliably and verify `WIFI_SSID`/`WIFI_PASS` before any OTA flash.
- **Pinout & sensor bus:**
  - I2C (`100 kHz`): `PIN_I2C_SDA = GPIO21`, `PIN_I2C_SCL = GPIO22`
    - `INA226` at `0x40` (bus voltage & current; stock `R100` `0.100 Ω` shunt caps measurement at `~0.79 A` / `~82 mV` drop — keep `SHUNT_OHM` and `MAX_CURRENT_A` consistent).
    - `BH1750` at `0x23` (`CONTINUOUS_HIGH_RES_MODE_2`, 0.5 lx resolution).
  - 1-Wire: `PIN_DS18B20 = GPIO4` (async non-blocking conversions, initial `85.0 °C` power-on reset sentinel filtered, 3-strike disconnect reporting).
  - Status LED: `PIN_STATUS_LED = GPIO2` (onboard blue LED, **active-HIGH**; handles boot blink signaling via `StatusLed::blink()` and non-blocking runtime heartbeat / 2-blink sensor fault indicator).
- **WROOM-32 pin guardrails:**
  - Never use `GPIO6`–`GPIO11` (internal SPI flash).
  - `GPIO34`, `GPIO35`, `GPIO36`, `GPIO39` are input-only with no internal pull-up/pull-down resistors.
  - Keep boot-strap `GPIO12` LOW at boot (3.3 V flash voltage); avoid holding `GPIO0` LOW or `GPIO2` externally HIGH during serial boot.
  - Do not use `ADC2` pins for `analogRead()` while Wi-Fi is active; use `ADC1` (`GPIO32`–`GPIO39`).
- **Non-blocking `loop()`:** Do not add `delay()` inside `loop()`. Keep `NetworkManager::update()` (`ArduinoOTA.handle()` + 10 s timer-gated Wi-Fi reconnect), `Sensors::update()` (50 ms INA226 coulomb integration + async DS18B20), `HttpService::processQueue()`, and `StatusLed::update()` responsive.
- **HTTP timeouts & OTA:** Keep HTTP client connect/read timeouts short (`400 ms`) so backend outages do not stall `loop()` or break OTA/integration. Preserve `board_build.partitions = min_spiffs.csv` in `firmware/platformio.ini` so OTA updates fit.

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
  - `201 Created`: Returned on both new inserts (`"status": "ok"`) **and** duplicate `(run_id, timestamp)` hits (`"status": "duplicate_ignored"`), along with `run_id` and `run_started_at` so the ESP32 dequeues duplicates and resets `mAh`/`mWh` accumulators when a new run starts.
  - `409 Conflict`: Returned when no run is currently active (`runs.ended_at IS NULL`); ESP32 clears idle readings, resets accumulators, and backs off briefly (`2 s`).
- **Other backend routes:** `GET /api/events` (SSE live stream of `reading` and `runs_changed` events), `GET /api/runs`, `POST /api/runs/start` (auto-closes any prior active run), `POST /api/runs/stop`, `GET /api/runs/{id}/data[?since=<unix_ts>]`, `DELETE /api/runs/{id}`, `DELETE /api/runs`, and `GET /` (serves `./static`).

## 5. Backend, SQLite & Frontend Conventions

- **SQLite single-connection pool:** `backend/main.go` uses `modernc.org/sqlite` (WAL mode, `foreign_keys=ON`) with `db.SetMaxOpenConns(1)` to avoid lock contention. Always call `rows.Close()` before issuing another query or DDL statement on `db` (see `ensureColumn`).
- **Protect telemetry hot path:** SSE (`GET /api/events`) and UI features must remain non-blocking (buffered channel fan-out after DB commit, capped client count) so slow or stalled browsers never block `POST /api/readings` or SQLite writes.
- **Idempotent schema migrations:** Any schema change must be safely migrated on startup inside `initDB()` without breaking existing `flashlight.db` files.
- **Run deletion guards:** Active runs (`ended_at IS NULL`) must not be deleted (`409 Conflict`).
- **Go routing:** Uses Go 1.22+ `http.ServeMux` method/path patterns (`"GET /api/runs/{id}/data"`).
- **Frontend (`backend/static/`):** Keep zero-build vanilla HTML/CSS/JS with relative `baseURL = ''` (works over localhost, LAN, or Tailscale). Preserve Chart.js performance settings (`parsing: false`, `normalized: true`, `animation: false`) for multi-hour 1 Hz runs.

## 6. Secrets & Git Safety

- **Never commit** `firmware/include/secrets.h`, `**/secrets.h`, `*.db*`, or `.pio/` artifacts.
- Never hardcode Wi-Fi credentials, passwords, or private tokens in tracked files.
- If a new secret/config macro is added to `secrets.h`, document a placeholder for it in `firmware/include/secrets.h.example` and `README.MD`.
