# Flashlight Test Bench Logger

A small ESP32-based logger for flashlight testing. It measures battery current and voltage, head temperature, and ambient light, and serves the readings over Wi-Fi.

## Hardware

**Board: AI-Thinker ESP32-CAM**, used **without** an SD card and **without** the camera module. Only the ESP32 itself and its GPIO pins are used.

| Sensor  | Measures                    | Interface | Address / Pin |
|---------|-----------------------------|-----------|---------------|
| INA226  | Battery voltage and current | I2C       | `0x40`        |
| BH1750  | Light level (lux)           | I2C       | `0x23`        |
| DS18B20 | Temperature                 | 1-Wire    | GPIO13        |

### Pin mapping

```cpp
#define PIN_I2C_SDA 14
#define PIN_I2C_SCL 15
#define PIN_DS18B20 13
```

| Signal  | GPIO |
|---------|------|
| I2C SDA | 14   |
| I2C SCL | 15   |
| DS18B20 | 13   |

Since no SD card is used, GPIO13, GPIO14 and GPIO15 are free for these sensors.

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

## Configuration

### Wi-Fi credentials

Set your Wi-Fi name and password, and Go backend URL in `include/secrets.h`:

Do not commit this file to a public repository.

### Static IP

Set the ESP32's static IP in `platformio.ini`. But first you need to config it to work with OTA firmware update. Feels free to use CH340 as wired console.
I just don't like the wiring job!

## Build and upload

This project uses [PlatformIO](https://platformio.org/) extension on VSCode, Go as backend, database processing and serving HTML static file.
After flashing success, just power on ESP32 with 5V supply.

## Troubleshooting

- **DS18B20 not detected or dropping out:** check the data line first. With the sensor idle and powered, DATA should sit near 3.3 V. Loose Dupont or breadboard contacts are a common cause of intermittent failures.
- **Current reads too low or maxes out:** the shunt limit is about 0.8 A for R100; see "Sensor settings" above.
- **Do not initialize `SD_MMC`:** it would claim GPIO13 (and others) used by the sensors.