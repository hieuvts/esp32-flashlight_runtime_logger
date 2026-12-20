# Flashlight Test Bench Logger

An ESP32 (ESPHome) + Go/SQLite telemetry logger and live web dashboard for flashlight runtime and thermal testing. It measures battery voltage and current (integrating `mAh` and `mWh` at 10 Hz), head temperature, and relative light output (`lux`), streaming readings every 2 seconds over Wi-Fi with one-click MOSFET power control and local low-voltage battery protection (LVP).

## Hardware

**Board: DOIT ESP32 DevKit V1 (`ESP32-WROOM-32`)** *(migrated from an earlier AI-Thinker ESP32-CAM setup to use dedicated, non-strapping sensor pins)*.

| Component | Function | Interface | Address / Pin |
|-----------|----------|-----------|---------------|
| INA226 | Battery voltage & current | I2C | `0x40` (`GPIO21` SDA / `GPIO22` SCL) |
| BH1750 | Light level (`lux`) | I2C | `0x23` (`GPIO21` SDA / `GPIO22` SCL) |
| 10k NTC (B=3950) | Head temperature (`°C`, fast thin-bead DIY probe) | Analog (`ADC1`) | `GPIO34` *(+ `GPIO35` reserved for 2nd NTC)* |
| DS18B20 *(optional)* | Fallback / auxiliary temperature (`°C`) | 1-Wire | `GPIO4` |
| IRLZ48N MOSFET | Electronic tailcap power switch (One-Click Start/Stop) | Digital out | `GPIO25` |
| Onboard Blue LED | Boot & sensor fault status | Digital | `GPIO2` (active-HIGH) |

### Pin mapping (`firmware/esphome.yaml.example`)

| Signal | GPIO |
|--------|------|
| I2C SDA (`INA226` + `BH1750`) | `GPIO21` |
| I2C SCL (`INA226` + `BH1750`) | `GPIO22` |
| Head Temperature (`10k NTC`, `ADC1`) | `GPIO34` *(+ `GPIO35` reserved for 2nd NTC)* |
| Aux Temperature (`DS18B20`, 1-Wire) | `GPIO4` |
| Flashlight Tailcap Switch (`IRLZ48N` Gate) | `GPIO25` |
| Status LED (Onboard Blue, active-HIGH) | `GPIO2` |

### Shunt & LVP settings (`firmware/esphome.yaml.example`)

```yaml
shunt_resistance: 0.100 ohm   # Stock R100 shunt on the INA226 module
max_current: 0.82A            # Upper limit for R100 (~81.92 mV max shunt drop)
lvp_cutoff_v: "2.90"          # Local ESP32 low-voltage cutoff (5s hold -> MOSFET OFF + stop run)
```

With the stock `R100` (`0.100 Ω`) shunt, the INA226 measures up to `~0.82 A`. For higher currents, replace the shunt resistor (for example with `0.010 Ω` / `R010`) and update `shunt_resistance` and `max_current` accordingly.

### Step-by-step wiring guide

#### 1. Logic & sensor connections (3.3 V rail only)

Power all sensor modules from the ESP32 **`3V3`** pin — ESP32 GPIOs are strictly **3.3 V logic** (not 5 V tolerant). Both `INA226` and `BH1750` share the same I2C bus (`GPIO21` / `GPIO22`) in parallel:

| Module / Pin | Connects to ESP32 DevKit V1 | Notes |
|--------------|-----------------------------|-------|
| **INA226** `VCC` (or `VS`) | `3V3` | Logic supply |
| **INA226** `GND` | `GND` | Common ground with ESP32 **and** test battery `-` |
| **INA226** `SDA` | `GPIO21` | Shared I2C data line |
| **INA226** `SCL` | `GPIO22` | Shared I2C clock line |
| **INA226** `A0`, `A1` | Leave open / `GND` | Default I2C address `0x40` |
| **BH1750** `VCC` | `3V3` | Logic supply |
| **BH1750** `GND` | `GND` | Common ground |
| **BH1750** `SDA` | `GPIO21` | Shared I2C data line (parallel with INA226 `SDA`) |
| **BH1750** `SCL` | `GPIO22` | Shared I2C clock line (parallel with INA226 `SCL`) |
| **BH1750** `ADDR` | Leave open or `GND` | Selects I2C address `0x23` (`3V3` changes it to `0x5C`) |
| **DS18B20** `VDD` (Red) | `3V3` | 3.3 V supply (avoid parasite power mode) |
| **DS18B20** `GND` (Black) | `GND` | Common ground |
| **DS18B20** `DQ` / `DATA` (Yellow) | `GPIO4` | **Add `4.7 kΩ` pull-up resistor between `GPIO4` and `3V3`** (skip only if your breakout board already has one soldered on) |

#### 2. High-current battery & flashlight path (INA226 shunt)

Keep the high-current loop on short, thick wires and **off** the breadboard. Wire the INA226 on the **high side** between Battery `+` and Flashlight `+`:

```text
  [Battery +] ──────► [IN+ (VIN+)]  INA226 Shunt  [IN- (VIN-)] ──────► [Flashlight +]
                           │
                           └──► [VBUS] (tie VBUS to IN+ so INA226 measures battery voltage!)

  [Battery -] ──────┬────────────────────────────────────────────────► [Flashlight -]
                    │
                    └──────► [ESP32 GND / INA226 GND] (dedicated ground reference wire; carries no load current)
```

- **Important (`VBUS` pin on INA226 breakouts):** Most purple/blue CJMCU-226 / GY-226 modules do **not** internally bridge `VBUS` to `IN+`. Run a small jumper wire from **`VBUS` to `IN+`** (Battery `+`) — otherwise current will read fine, while `voltage_v` reads `0.00 V`!
- **Polarity check:** Current flows **into `IN+` (`VIN+`)** and **out of `IN-` (`VIN-`)** toward the flashlight load. If wired backward, current will read negative.

#### 3. Electronic tailcap switch (`IRLZ48N` N-MOSFET on `GPIO25`)

To start and stop the flashlight at exact `t = 00:00` from the Web UI (with the flashlight's tailcap removed), keep the **entire positive path above untouched** and insert an **`IRLZ48N` logic-level N-channel MOSFET** on the negative return path:

```text
  POSITIVE SIDE (untouched):
  [Battery +] ──────► [INA226 IN+ & VBUS] ──(Shunt)── [INA226 IN-] ──────► [Flashlight +]

  NEGATIVE SIDE (IRLZ48N TO-220, printed label facing you, pins left-to-right: 1=Gate, 2=Drain, 3=Source):
                                ┌───────────────────┐
                                │      IRLZ48N      │
                                │ (Label facing u)  │
                                └┬────────┬────────┬┘
                                 │1:Gate  │2:Drain │3:Source
                                 │        │        │
  [ESP32 GPIO25] ────[ 330 Ω ]───┼──┐     │        └───► [Battery -] & [ESP32 GND]
                                    │     │
                           [ 10 kΩ ]│     └────────────► [Flashlight - (bare tail tube)]
                                    │
                                    └──────────────────► [GND]
```

- **`10 kΩ` pull-down (`Gate` → `GND`):** Keeps the MOSFET strictly **OFF** while the ESP32 boots or resets.
- **`330 Ω` series resistor (`GPIO25` → `Gate`):** Protects the ESP32 pin from gate-capacitance surge spikes.
- **TO-220 metal tab warning:** The metal heatsink tab on the back of `IRLZ48N` is internally connected to **Pin 2 (`Drain` = `Flashlight -`)**. Keep it insulated so it does not touch `GND` or `Battery +`.

#### 4. DIY `10k NTC` head temperature probe (`GPIO34` on `ADC1`)

A thin glass/epoxy-bead **`10k NTC` (`B = 3950`)** taped into a flashlight head fin responds much faster than a thick 6 mm `DS18B20` metal tube. Because Wi-Fi disables `ADC2` on the ESP32, **always wire analog NTC dividers to `ADC1` pins (`GPIO32`–`GPIO39`)**:

```text
  [ESP32 3V3] ────[ 10 kΩ fixed resistor ]────┬────► [ESP32 GPIO34] (Head NTC; GPIO35 reserved for 2nd NTC)
                                              │
                                       [ 10k NTC bead ]  (+ optional 100 nF ceramic cap in parallel to smooth ADC noise)
                                              │
  [ESP32 GND] ────────────────────────────────┴────► [GND]
```

## Prerequisites

### Hardware
- **ESP32-WROOM-32 development board** (DOIT ESP32 DevKit V1 or compatible `esp32dev` board)
- **INA226**, **BH1750**, and **`10k NTC` (`B=3950`)** + `10 kΩ` divider resistor (and/or optional **DS18B20** + `4.7 kΩ` pull-up)
- **`IRLZ48N` logic-level N-MOSFET** + `330 Ω` & `10 kΩ` gate resistors (for electronic tailcap switching)
- **5 V power supply** (via Micro-USB or `VIN`)

### Software
- **[Go](https://go.dev/)** (matching `backend/go.mod`; no C compiler / CGO required since the backend uses pure-Go SQLite)
- **[ESPHome](https://esphome.io/)** (Docker dashboard or CLI) for wireless OTA compilation and flashing

## Setup & Usage Tutorial

### 1. Start the Go backend

Run the server from inside the `backend/` directory (so `./flashlight.db` and `./static` resolve cleanly):

```bash
cd backend
go run .
```

The server listens on `http://0.0.0.0:8080` and automatically initializes `flashlight.db`. Open `http://localhost:8080` in your browser to verify the dashboard loads.

### 2. Configure and flash ESPHome firmware

All firmware logic lives in modular Git-tracked packages under `firmware/packages/` (`hardware.yaml`, `sensors.yaml`, `diagnostics.yaml`, `backend_sync.yaml`), so your ESPHome Dashboard config is only **~45 lines** (`firmware/esphome.yaml.example`):

1. Paste `firmware/esphome.yaml.example` (or your local gitignored `firmware/esphome.yaml`) **once** into your ESPHome Dashboard.
2. Fill in `backend_url` / `backend_stop_url` (LAN IP of the PC running `go run .`), `wifi` credentials, `ota.password`, and `api.encryption.key`.
3. Click **Install (Wirelessly / OTA)** — ESPHome automatically fetches `firmware/packages/*.yaml` from GitHub `main` (`refresh: 30s`), compiles, and flashes over Wi-Fi while serving the fast local ESP32 Web UI at `http://<esp32-ip>/`.

### 3. Start and stop a logging run

1. Connect the test battery and bare flashlight tail tube (`Flashlight -` → `IRLZ48N Drain`). The MOSFET keeps the flashlight **OFF** (`ALWAYS_OFF`).
2. *(Optional)* Click **`Load: OFF`** in the **ESP32 Node** bar on `http://localhost:8080` to verify wiring or tap-select your flashlight's mode, then switch back to `Load: OFF`.
3. Click **+ New Run**, fill in the flashlight/battery/mode details, and click **Start Run** — the Go backend automatically switches the ESP32 MOSFET **ON** at `t = 00:00` and streams live charts via Server-Sent Events (`GET /api/events`).
4. Click **Stop Run** when finished (or let the ESP32's local `2.90 V` LVP cutoff automatically switch the MOSFET OFF and stop the run).

- **CLI (`curl`):**
  ```bash
  curl -X POST http://localhost:8080/api/runs/start \
    -H "Content-Type: application/json" \
    -d '{"name":"High Mode Test","flashlight":"Convoy S2+","battery":"18650 3500mAh","mode_label":"High","ambient_temp_c":25.0}'

  curl -X POST http://localhost:8080/api/runs/stop
  ```

## Troubleshooting

- **Current reads too low or flatlines near `0.82 A`:** The stock `R100` (`0.100 Ω`) shunt saturates at `~0.819 A` (`81.92 mV`); replace with a lower-value shunt (e.g. `R010`) for multi-amp modes.
- **DS18B20 not detected or dropping out:** Check the `GPIO4` data line and `4.7 kΩ` pull-up to `3.3 V`.
