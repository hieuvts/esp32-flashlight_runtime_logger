#pragma once
#include "telemetry.h"

namespace HttpService {
  void init();
  void enqueue(const TelemetrySnapshot& data);
  void processQueue(); // Drains backlog in loop()
  bool isServerOnline();
  bool isBackingOff();
  size_t getQueueSize();
}