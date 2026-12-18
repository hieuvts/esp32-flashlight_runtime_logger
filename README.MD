# Flashlight Test Bench Logger

An ESP32 + Go/SQLite telemetry logger and live web dashboard for flashlight runtime and thermal testing. It measures battery voltage and current (integrating `mAh` and `mWh`), head temperature, and relative light output (`lux`), streaming 1 Hz readings over Wi-Fi.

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

### Pin mapping (`firmware/src/sensors.cpp` & `status_led.cpp`)

```cpp
#define PIN_I2C_SDA 21
#define PIN_I2C_SCL 22
#define PIN_DS18B20 4
// Onboard status LED: GPIO2 (active-HIGH)
```

| Signal | GPIO |
|--------|------|
| I2C SDA | `GPIO21` |
| I2C SCL | `GPIO22` |
| DS18B20 (1-Wire) | `GPIO4` |
| Status LED (Blue) | `GPIO2` |

### Sensor settings

```cpp
const float SHUNT_OHM     = 0.100f;  // 0.1 ohm (R100) shunt on the INA226 module
const float MAX_CURRENT_A = 0.790f;  // upper limit for this shunt (~82 mV max drop)
```

With the stock `R100` shunt, the INA226 measures up to ~0.79 A. For higher currents, replace the shunt resistor (for example with `0.010 Ω` / `R010`) and update `SHUNT_OHM` and `MAX_CURRENT_A` accordingly.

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
- **INA226**, **BH1750**, and **DS18B20** sensors (plus a `4.7 kΩ` pull-up resistor if needed)
- **5 V power supply** (via Micro-USB or `VIN`)

### Software
- **[Go](https://go.dev/)** (matching `backend/go.mod`; no C compiler / CGO required since the backend uses pure-Go SQLite)
- **[VS Code](https://code.visualstudio.com/)** with the **[PlatformIO](https://platformio.org/)** extension (or the PlatformIO CLI `pio`)

## Setup & Usage Tutorial

### 1. Configure Wi-Fi and backend URL

Copy the example secrets template to `firmware/include/secrets.h`:

```bash
cp firmware/include/secrets.h.example firmware/include/secrets.h
```

Edit `firmware/include/secrets.h` with your Wi-Fi credentials and the LAN IP of the machine running the Go backend:

```cpp
#define WIFI_SSID   "your-wifi-ssid"
#define WIFI_PASS   "your-wifi-password"
#define BACKEND_URL "http://192.168.1.10:8080/api/readings"
```

`secrets.h` is gitignored — never commit real credentials to a public repository.

### 2. Start the Go backend

Run the server from inside the `backend/` directory (so `./flashlight.db` and `./static` resolve cleanly):

```bash
cd backend
go run .
```

The server listens on `http://0.0.0.0:8080` and automatically initializes `flashlight.db`. Open `http://localhost:8080` in your browser to verify the dashboard loads.

### 3. Build and flash the ESP32 firmware

Open the `firmware/` folder in VS Code with PlatformIO (or run `pio` from inside `firmware/`):

- **Compile check:** `pio run` (outputs `firmware/.pio/build/esp32dev/firmware.bin`).
- **Wired flash:** By default, `firmware/platformio.ini` is configured for serial upload (`115200` baud monitor). On boot, the onboard blue status LED (`GPIO2`) blinks **2x** if the INA226 initialized cleanly (**5x** if INA226 failed); during runtime it blinks **1x** every 10 s when all sensors are healthy, or **2x** every 10 s if any sensor is missing.
- **Wireless OTA updates (after initial flash):** Assign a static DHCP lease for the ESP32 on your router, then uncomment `upload_protocol = espota`, `upload_port = <esp32-ip>`, and `upload_flags` in `firmware/platformio.ini`.

> **Board Quirk & Initial Flashing Note (Current DevKit V1 Unit):**
> Currently this specific ESP32-WROOM-32 board runs **ESPHome** firmware, working flawlessly over Wi-Fi and ESPHome OTA, but has not been flashable via an external CH340 UART adapter (tested wired to both `TX0/RX0` and `TX2/RX2`, and powered from both `VIN` 5 V and `3V3`).
> - *Why external CH340 fails on DevKit V1:* The board already has an onboard USB-to-UART chip wired to `TX0`/`RX0` (`GPIO1`/`GPIO3`) that contends with an external adapter on `RX0`, and the ESP32 ROM bootloader ignores `TX2`/`RX2`.
> - *How to move from ESPHome to this PlatformIO firmware:* Either flash through the board's **Micro-USB** port with a data cable (holding `BOOT` during `Connecting...`), or double-check `WIFI_SSID`/`WIFI_PASS` in `firmware/include/secrets.h`, run `pio run`, and upload `firmware/.pio/build/esp32dev/firmware.bin` once via ESPHome's built-in web OTA updater (`http://<board-ip>/` with `web_server:` enabled). Once it reboots into this firmware, `ArduinoOTA` takes over for direct wireless uploads from PlatformIO.

### 4. Start and stop a logging run

The backend only records incoming readings while a run is active (`ended_at IS NULL`).

- **From the Web UI (recommended):** Open `http://localhost:8080`, click **+ New Run**, fill in the flashlight/battery/mode details, and click **Start Run**. Charts update live via Server-Sent Events (`GET /api/events`). Click **Stop Run** when finished.
- **From the CLI (`curl`):**
  ```bash
  curl -X POST http://localhost:8080/api/runs/start \
    -H "Content-Type: application/json" \
    -d '{"name":"High Mode Test","flashlight":"Convoy S2+","battery":"18650 3500mAh","mode_label":"High","ambient_temp_c":25.0}'

  curl -X POST http://localhost:8080/api/runs/stop
  ```

## Troubleshooting

- **DS18B20 not detected or dropping out:** Check the `GPIO4` data line and `4.7 kΩ` pull-up first. With the sensor idle and powered at `3.3 V`, `DATA` should measure ~3.3 V. Loose breadboard or Dupont contacts are the most common cause of intermittent `-127 °C` dropouts.
- **Current reads too low or maxes out near `0.8 A`:** The stock `R100` (`0.100 Ω`) shunt saturates around `0.79 A`; see **Sensor settings** above.
