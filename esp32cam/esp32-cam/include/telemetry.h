#pragma once
#include <Arduino.h>

struct TelemetrySnapshot {
  int64_t timestamp = 0; // Unix epoch seconds
  float voltage_v   = 0.0f;
  float current_ma  = 0.0f;
  float lux         = -1.0f;
  float temp_c      = -127.0f;
  double capacity_mah = 0.0;
  double energy_mwh   = 0.0;

  bool has_voltage  = false;
  bool has_current  = false;
  bool has_lux      = false;
  bool has_temp     = false;
};