# AGENTS.md — Flashlight Runtime & Thermal Logger

Concise project instructions for coding agents working in this repository.

## 1. Repository Layout

- `firmware/` — **ESPHome (`esp-idf`)** configuration for a **DOIT ESP32 DevKit V1 (`ESP32-WROOM-32`)**.
  - `packages/` — Modular, Git-tracked ESPHome packages pulled automatically via `packages:` from GitHub `main`:
    - `hardware.yaml` — ESP-IDF FreeRTOS config, Web Server v3 (port 80), SNTP, I2C/1-Wire buses, `GPIO2` status LED, and `GPIO25` MOSFET switch.
    - `sensors.yaml` — `INA226` (100 ms internal integration, 2 s UI throttle), `mAh`/`mWh` integrators, `BH1750`, `GPIO34` `10k NTC`, and `GPIO4` `DS18B20`.
    - `diagnostics.yaml` — ESP32 dual-core CPU %, RAM %, Free Heap, Loop Time, Wi-Fi RSSI, and Uptime.
    - `backend_sync.yaml` — Local `2.90 V` LVP cutoff, 10 s LED health heartbeat, and 2 s `POST /api/readings` sync.
  - `esphome.yaml.example` — Short (~45-line) Git-tracked loader template with placeholder LAN IPs/credentials that pulls `firmware/packages/*.yaml`.
  - `esphome.yaml` — Gitignored local ~45-line loader config pasted once into the external ESPHome Docker dashboard.
- `backend/` — Single-file Go HTTP server (`main.go`) using pure-Go SQLite (`modernc.org/sqlite`, no CGO) + `main_test.go` unit tests.
  - `static/` — Zero-build vanilla HTML/CSS/JS + Chart.js dashboard (`index.html`, `css/style.css`, `js/app.js`, `js/chart.js`) with live SSE updates, ESP32 self-diagnostics panel, MOSFET load toggle, and Run Start/Stop/Delete controls.
  - `scripts/sim_esp32/` — Standalone Go CLI simulator for streaming synthetic ESP32 telemetry during UI/backend testing.
  - `flashlight.db` (`-wal`, `-shm`) — Gitignored SQLite database created at runtime.

## 2. Build, Run & Flash Commands

- **Go backend** (run with `backend/` as the working directory so default `./flashlight.db` and `./static` paths resolve; also configurable via `-addr`/`FLOG_ADDR`, `-db`/`FLOG_DB`, `-static`/`FLOG_STATIC`, `-esp-url`/`FLOG_ESP_URL`):
  ```bash
  cd backend
  go run .
  ```
  Listens on `http://0.0.0.0:8080`. Run tests via `go test ./...` inside `backend/`.
- **ESP32 firmware (ESPHome):**
  - Edit modular YAML files under `firmware/packages/*.yaml`, push to GitHub `main`, and click **Install (OTA)** in the external ESPHome Docker dashboard (the short `esphome.yaml` pulls `firmware/packages/*.yaml` automatically with `refresh: 30s`).

## 3. ESP32-WROOM-32 (DOIT DevKit V1) Hardware & Firmware Rules

- **Board & flashing quirk:**
  - DOIT ESP32 DevKit V1 (`ESP32-WROOM-32`, **strictly 3.3 V GPIO logic — never feed 5 V into any GPIO**).
  - Wired UART flashing does not work on this unit; **ESPHome wireless OTA** is the sole flashing path. Always preserve valid `wifi:`, `ota:`, `web_server:`, and `reboot_timeout: 0s` on `api:`/`wifi:` so long runs never reboot mid-test.
- **Pinout & peripherals:**
  - I2C (`100 kHz`): `GPIO21` (`SDA`), `GPIO22` (`SCL`)
    - `INA226` at `0x40` (sampled at `100 ms` internally for trapezoidal `mAh`/`mWh` integration; stock `R100` `0.100 Ω` shunt caps measurement at `~0.819 A` / `81.92 mV` — keep `shunt_resistance` and `max_current: 0.82A` consistent; `VBUS` must be tied to `IN+`).
    - `BH1750` at `0x23` (`2 s` update interval).
  - Analog `ADC1`: `GPIO34` (`10k NTC`, `B=3950`, `DOWNSTREAM` below a fixed `10 kΩ` resistor from `3V3`, `12db` attenuation; `GPIO35` reserved for 2nd NTC). Never use `ADC2` pins for analog reads while Wi-Fi is active.
  - 1-Wire (optional fallback): `GPIO4` (`DS18B20` with `4.7 kΩ` pull-up to `3V3`).
  - Electronic tailcap MOSFET switch: `GPIO25` → `IRLZ48N` Gate (`330 Ω` series + `10 kΩ` pull-down to `GND`, `restore_mode: ALWAYS_OFF`, exposed via ESPHome REST API `POST /switch/flashlight/turn_on|turn_off|toggle`).
  - Local Low-Voltage Protection (LVP): ESP32 monitors `ina_bus_v_fast` every `1 s`; if voltage stays below `lvp_cutoff_v` (`2.90 V`) for `5 s` while MOSFET is ON, ESP32 turns MOSFET OFF locally and posts `{"reason":"lvp",...}` to `POST /api/runs/stop`.
  - Status LED: `GPIO2` (onboard blue LED, active-HIGH; 10 s heartbeat: 1x blink = all sensors healthy, 2x blinks = missing sensor).
- **WROOM-32 pin guardrails:**
  - Never use `GPIO6`–`GPIO11` (internal SPI flash).
  - `GPIO34`, `GPIO35`, `GPIO36`, `GPIO39` are input-only with no internal pull-up/pull-down resistors.
  - Keep `http_request.timeout` sub-second (`800ms`) so backend outages never stall sensor sampling or OTA.

## 4. ESP32 ↔ Go Backend API Contract

- **Telemetry ingest (`POST /api/readings`, every `2 s`):**
  ```json
  {
    "timestamp": 1765000000,
    "lux": 123.5,
    "temp_c": 38.2,
    "voltage_v": 3.912,
    "current_ma": 450.12,
    "capacity_mah": 12.345,
    "energy_mwh": 48.912,
    "device": {
      "mosfet_on": true,
      "cpu_pct": 5.3,
      "ram_used_pct": 31.9,
      "heap_free_kb": 223.0,
      "heap_total_kb": 327.0,
      "loop_time_ms": 32.0,
      "rssi_dbm": -59.0,
      "uptime_s": 1420
    }
  }
  ```
  - `timestamp` is Unix epoch seconds from SNTP (`0` falls back to `time.Now().Unix()`). All sensor fields are nullable (`null` when unavailable). Optional `"device"` updates in-memory ESP32 diagnostics (even when `409`) without touching SQLite.
- **Status code semantics:**
  - `201 Created`: Returned on new inserts (`"status": "ok"`) and duplicate `(run_id, timestamp)` hits (`"status": "duplicate_ignored"`), with `run_id` and `run_started_at` (ESP32 resets `mAh`/`mWh` when `run_id` switches).
  - `409 Conflict`: Returned when no run is active (`runs.ended_at IS NULL`); ESP32 resets accumulators (and turns MOSFET OFF if a run just ended).
- **Other backend routes:** `GET /api/events` (SSE stream of `reading`, `runs_changed`, and `device` events), `GET /api/device`, `POST /api/device/power` (`{"action":"on"|"off"|"toggle"}`), `GET /api/runs`, `POST /api/runs/start` (auto-closes prior active run + switches ESP32 MOSFET ON), `POST /api/runs/stop` (accepts optional `{"reason":"lvp",...}` + switches MOSFET OFF), `GET /api/runs/{id}/data[?since=<unix_ts>]`, `DELETE /api/runs/{id}`, `DELETE /api/runs`, and `GET /` (serves `./static`).

## 5. Backend, SQLite & Frontend Conventions

- **SQLite single-connection pool:** `backend/main.go` uses `modernc.org/sqlite` (WAL mode, `foreign_keys=ON`) with `db.SetMaxOpenConns(1)`. Always call `rows.Close()` before issuing another query or DDL statement on `db` (see `ensureColumn`).
- **Protect telemetry hot path:** SSE (`GET /api/events`) and device diagnostics must remain non-blocking in-memory operations so slow browsers never block `POST /api/readings` or SQLite writes.
- **Idempotent schema migrations:** Any schema change must migrate safely on startup inside `initDB()` without breaking existing `flashlight.db` files.
- **Run deletion guards:** Active runs (`ended_at IS NULL`) must not be deleted (`409 Conflict`).
- **Frontend (`backend/static/`):** Keep zero-build vanilla HTML/CSS/JS with relative `baseURL = ''` and Chart.js performance settings (`parsing: false`, `normalized: true`, `animation: false`).

## 6. Secrets & Git Safety

- **Never commit** `firmware/esphome.yaml`, `**/secrets.yaml`, `**/secrets.h`, `*.db*`, or `.esphome/` / `.pio/` artifacts.
- Never hardcode real Wi-Fi credentials, OTA passwords, API keys, or private LAN tokens in tracked files. Keep `firmware/esphome.yaml.example` updated with safe placeholder values whenever `firmware/esphome.yaml` changes.
