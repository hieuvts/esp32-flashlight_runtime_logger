#pragma once
#include "telemetry.h"

namespace Sensors {
  void init();
  void update(); // Must be called frequently in loop() for async temp & capacity integration
  void resetAccumulators(); // Zero integrated mAh/mWh between runs
  bool isInaReady();
  TelemetrySnapshot getSnapshot();
}