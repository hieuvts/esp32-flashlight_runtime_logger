#pragma once

namespace StatusLed {
  void init();
  void setSensorFault(bool hasFault);
  void update(); // Non-blocking state machine; call every loop()
}