#include "sensors.h"
#include <Wire.h>
#include <OneWire.h>
#include <DallasTemperature.h>
#include <BH1750.h>
#include <INA226.h>

#define PIN_I2C_SDA 14
#define PIN_I2C_SCL 15
#define PIN_DS18B20 2

namespace {
  const float SHUNT_OHM       = 0.100f;
  const float MAX_CURRENT_A   = 0.790f;

  OneWire oneWire(PIN_DS18B20);
  DallasTemperature ds18b20(&oneWire);
  INA226 ina(0x40);
  BH1750 bh1750(0x23);

  bool inaReady     = false;
  bool bh1750Ready  = false;
  bool ds18b20Ready = false;

  unsigned long lastConversionRequest = 0;
  float currentTempC                  = -127.0f;
  bool hasValidTemp                   = false;
  uint8_t ds18b20ErrorCount           = 0;
  const uint8_t DS18B20_MAX_ERRORS    = 3;

  double integrated_mAh = 0.0;
  double integrated_mWh = 0.0;
  unsigned long lastIntegrationMicros = 0;
}

void Sensors::init() {
  Wire.begin(PIN_I2C_SDA, PIN_I2C_SCL, 100000);

  if (ina.begin()) {
  inaReady = true;
  int calErr = ina.setMaxCurrentShunt(MAX_CURRENT_A, SHUNT_OHM);
  ina.setAverage(2);
  ina.setBusVoltageConversionTime(4);
  ina.setShuntVoltageConversionTime(4);
  if (calErr == 0 && ina.isCalibrated()) {
      inaReady = true;
      Serial.println("[INA226] Initialized and calibrated (0x40, R100).");
    } else {
      inaReady = false;
      Serial.printf("[INA226] Error: Detected at 0x40, but calibration failed (err=%d)!\n", calErr);
    }
  } else {
    inaReady = false;
    Serial.println("[INA226] Warning: Module not detected at 0x40!");
  }

  if (bh1750.begin(BH1750::CONTINUOUS_HIGH_RES_MODE_2)) {
    bh1750Ready = true;
    Serial.println("[BH1750] Initialized (0x23, 0.5 lx mode).");
  } else {
    Serial.println("[BH1750] Warning: Module not detected at 0x23!");
  }

  ds18b20.begin();
  ds18b20.setWaitForConversion(false); // Non-blocking reads
  if (ds18b20.getDeviceCount() > 0) {
    ds18b20Ready = true;
    ds18b20.requestTemperatures();
    lastConversionRequest = millis();
    Serial.printf("[DS18B20] Initialized (%d probe found on GPIO %d).\n",
                  ds18b20.getDeviceCount(), PIN_DS18B20);
  } else {
    Serial.printf("[DS18B20] Warning: Probe not detected on GPIO %d!\n", PIN_DS18B20);
  }

  lastIntegrationMicros = micros();
}

void Sensors::update() {
  unsigned long now = millis();

  // Async DS18B20 temperature read (1000 ms poll > 750 ms 12-bit conversion window)
  if (ds18b20Ready && (now - lastConversionRequest >= 1000)) {
    float t = ds18b20.getTempCByIndex(0);
    bool isPowerOnReset = (!hasValidTemp && t == 85.0f);
    if (t > -55.0f && t < 125.0f && !isPowerOnReset) {
      currentTempC      = t;
      hasValidTemp      = true;
      ds18b20ErrorCount = 0;
    } else {
      if (ds18b20ErrorCount < DS18B20_MAX_ERRORS) {
        ds18b20ErrorCount++;
      }
      if (ds18b20ErrorCount >= DS18B20_MAX_ERRORS) {
        currentTempC = -127.0f; // Report disconnected after consecutive failures
      }
    }
    ds18b20.requestTemperatures();
    lastConversionRequest = now;
  }

  // Rate-limit INA226 sampling & integration to 50 ms (50,000 µs)
  // Guarantees fresh data past the 35.2 ms ADC cycle and frees the I2C bus
  unsigned long nowMicros = micros();
  if (inaReady && (nowMicros - lastIntegrationMicros >= 50000)) {
    double dt_hours = (nowMicros - lastIntegrationMicros) / 3600000000.0;
    lastIntegrationMicros = nowMicros;

    float mA = ina.getCurrent_mA();
    float v  = ina.getBusVoltage();
    if (mA > 0.05f) { // Noise gate
      integrated_mAh += (mA * dt_hours);
      integrated_mWh += (v * mA * dt_hours);
    }
  }
}

TelemetrySnapshot Sensors::getSnapshot() {
  TelemetrySnapshot s;
  // Only assign timestamp if NTP has successfully synced (epoch > ~2023)
  time_t now = time(nullptr);
  if (now > 1700000000) {
    s.timestamp = (int64_t)now; // ESP32 is the source of truth
  } else {
    s.timestamp = 0;             // Triggers Go backend to fallback to time.Now().Unix()
  }

  if (inaReady) {
    s.voltage_v    = ina.getBusVoltage();
    s.current_ma   = ina.getCurrent_mA();
    s.has_voltage  = true;
    s.has_current  = true;
  }

  if (bh1750Ready) {
    float lux = bh1750.readLightLevel();
    if (lux >= 0.0f) {
      s.lux = lux;
      s.has_lux = true;
    }
  }

  if (ds18b20Ready && currentTempC > -100.0f) {
    s.temp_c   = currentTempC;
    s.has_temp = true;
  }

  s.capacity_mah = integrated_mAh;
  s.energy_mwh   = integrated_mWh;
  return s;
}

bool Sensors::isInaReady() {
  return inaReady;
}

void Sensors::resetAccumulators() {
  integrated_mAh = 0.0;
  integrated_mWh = 0.0;
  lastIntegrationMicros = micros();
}