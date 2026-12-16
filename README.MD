# Flashlight Test Bench Logger

An ESP32 + Go/SQLite telemetry logger and live web dashboard for flashlight runtime and thermal testing. It measures battery voltage and current (integrating `mAh` and `mWh`), head temperature, and relative light output (`lux`), streaming 1 Hz readings over Wi-Fi.

## Hardware

**Board: DOIT ESP32 DevKit V1 (`ESP32-WROOM-32`)** *(migrated from an earlier AI-Thinker ESP32-CAM setup to use dedicated, non-strapping sensor pins)*.

| Component | Function | Interface | Address / Pin |
|-----------|----------|-----------|---------------|
| INA226 | Battery voltage & current | I2C | `0x40` |
| BH1750 | Light level (`lux`) | I2C | `0x23` |
| DS18B20 | Head temperature (`°C`) | 1-Wire | `GPIO4` |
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

### Wiring notes

- Power all sensors from the **`3V3`** pin (ESP32 GPIOs are strictly **3.3 V logic**, not 5 V tolerant — do not feed 5 V data lines from `VIN` into a GPIO).
- DS18B20 requires a `4.7 kΩ` pull-up resistor between `DATA` (`GPIO4`) and `3.3 V` (skip if using a breakout module that already includes one).
- Keep the high-current path (battery, INA226 shunt, flashlight) on short, thick wires and off the breadboard.
- Connect ESP32 `GND` to the battery negative terminal with its own dedicated ground wire.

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
