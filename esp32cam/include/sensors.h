#pragma once
#include "telemetry.h"

namespace Sensors {
  void init();
  void update(); // Must be called frequently in loop() for async temp & capacity integration
  bool isInaReady();
  TelemetrySnapshot getSnapshot();
}