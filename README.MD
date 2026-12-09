# Flashlight Test Bench Logger

A small ESP32-based logger for flashlight testing. It measures battery current and voltage, head temperature, and ambient light, and serves the readings over Wi-Fi.

## Hardware

**Board: AI-Thinker ESP32-CAM**, used **without** an SD card and **without** the camera module. Only the ESP32 itself and its GPIO pins are used.

| Sensor  | Measures                    | Interface | Address / Pin |
|---------|-----------------------------|-----------|---------------|
| INA226  | Battery voltage and current | I2C       | `0x40`        |
| BH1750  | Light level (lux)           | I2C       | `0x23`        |
| DS18B20 | Temperature                 | 1-Wire    | GPIO2         |

### Pin mapping

```cpp
#define PIN_I2C_SDA 14
#define PIN_I2C_SCL 15
#define PIN_DS18B20 2
```

| Signal  | GPIO |
|---------|------|
| I2C SDA | 14   |
| I2C SCL | 15   |
| DS18B20 | 2    |

Since no SD card is used, GPIO2, GPIO14 and GPIO15 are free for these sensors. Note that `GPIO2` is an ESP32-CAM boot-strapping pin: if wired UART flashing fails while `IO0` is grounded, temporarily disconnect the DS18B20 data/pull-up line (OTA updates are unaffected).

### Sensor settings

```cpp
const float SHUNT_OHM     = 0.100f;  // 0.1 ohm (R100) shunt on the INA226 module
const float MAX_CURRENT_A = 0.790f;  // upper limit for this shunt (~82 mV max drop)
```

With the stock R100 shunt, the INA226 can only measure up to about 0.8 A. For higher currents, replace the shunt (for example with 0.01 ohm) and update `SHUNT_OHM` and `MAX_CURRENT_A` accordingly.

### Wiring notes

- Power all sensors from the 3.3 V pin.
- DS18B20: needs a 4.7 kOhm pull-up between DATA and 3.3 V (skip it if your module already has one).
- Keep the high-current path (battery, shunt, flashlight) on short, thick wires and off the breadboard.
- Connect the logic ground to the battery negative terminal with its own wire.

## Prerequisites

### Hardware
- **AI-Thinker ESP32-CAM** (camera module and SD card are not required)
- **INA226**, **BH1750**, and **DS18B20** sensors (plus a 4.7 kOhm pull-up resistor for DS18B20 if your module does not include one)
- **5 V power supply** for normal operation
- **USB-to-TTL serial adapter** (e.g., CH340 or FTDI) for the initial wired firmware flash

### Software
- **[Go](https://go.dev/)** (matching `backend/go.mod`; no C compiler / CGO required since the backend uses pure-Go SQLite)
- **[VS Code](https://code.visualstudio.com/)** with the **[PlatformIO](https://platformio.org/)** extension (or the PlatformIO CLI `pio`)

## Setup & Usage Tutorial

### 1. Configure Wi-Fi and backend URL

Copy the example secrets template to `esp32cam/include/secrets.h`:

```bash
cp esp32cam/include/secrets.h.example esp32cam/include/secrets.h
```

Edit `esp32cam/include/secrets.h` and set your Wi-Fi credentials and the LAN IP of the machine running the Go backend:

```cpp
#define WIFI_SSID   "your-wifi-ssid"
#define WIFI_PASS   "your-wifi-password"
#define BACKEND_URL "http://192.168.1.10:8080/api/readings"
```

`secrets.h` is gitignored — do not commit real credentials to a public repository.

### 2. Start the Go backend

Run the server from inside the `backend/` directory (so `flashlight.db` and `./static` resolve cleanly):

```bash
cd backend
go run .
```

The server listens on `http://0.0.0.0:8080` and automatically initializes `flashlight.db`. Open `http://localhost:8080` in your browser to verify the dashboard loads.

### 3. Build and flash the ESP32 firmware

Open the `esp32cam/` folder in VS Code with PlatformIO (or run `pio` from inside `esp32cam/`).

- **First-time wired flash (USB-to-TTL / CH340):**
  1. Temporarily comment out `upload_protocol = espota` and `upload_port` in `esp32cam/platformio.ini` (and set `monitor_port` to your serial COM/tty port).
  2. Connect `IO0` to `GND`, press reset, upload the firmware, then remove the `IO0` jumper and reset.
  3. Watch the serial monitor (`115200` baud) to see the ESP32's IP address and sensor initialization logs. On boot, the onboard red status LED blinks **2x** if the INA226 initialized cleanly (**5x** if INA226 failed).
- **Wireless OTA updates (after the first flash):**
  1. Assign a static DHCP lease for the ESP32 on your router (recommended) and set that IP as `upload_port` in `esp32cam/platformio.ini` with `upload_protocol = espota`.
  2. Power the ESP32 from a 5 V supply and upload over Wi-Fi without needing the CH340 wiring.

### 4. Start and stop a logging run

The backend only stores incoming readings while a run is active (`ended_at IS NULL`).

Start a new run:

```bash
curl -X POST http://localhost:8080/api/runs/start \
  -H "Content-Type: application/json" \
  -d '{"name":"High Mode Test","flashlight":"Convoy S2+","battery":"18650 3500mAh","mode_label":"High","ambient_temp_c":25.0}'
```

Open `http://localhost:8080` to watch live voltage, current, capacity, energy, lux, and temperature charts (with zoom, smoothing, interval averaging, and CSV export).

Stop the active run when finished:

```bash
curl -X POST http://localhost:8080/api/runs/stop
```

## Troubleshooting

- **DS18B20 not detected or dropping out:** check the data line first. With the sensor idle and powered, DATA should sit near 3.3 V. Loose Dupont or breadboard contacts are a common cause of intermittent failures.
- **Current reads too low or maxes out:** the shunt limit is about 0.8 A for R100; see "Sensor settings" above.
- **Do not initialize `SD_MMC`:** it would claim GPIO2, GPIO14, and GPIO15 used by the sensors.