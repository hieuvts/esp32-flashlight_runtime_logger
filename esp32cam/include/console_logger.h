#pragma once
#include "telemetry.h"

namespace ConsoleLogger {
  void init(unsigned long baud = 115200);
  void printBanner();
  void log(const TelemetrySnapshot& data, bool isBackingOff);
}