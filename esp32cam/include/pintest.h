#pragma once
#include <Arduino.h>

// Temporary GPIO leakage test (delete after use).
// 1) Disconnect ALL wires from the tested pins.
// 2) Put this file in include/.
// 3) Non-blocking: OTA / HttpService keep running.
//
// Every 10 s the pins cycle: OUTPUT HIGH -> OUTPUT LOW -> INPUT_PULLUP.
// Measure each pin to GND with the multimeter.
// Healthy pin: ~3.3 V, ~0 V, ~3.3 V.
namespace PinTest {

  const uint8_t  PINS[]   = {13, 2};   // 13 = suspect pin, 2 = control pin
  const uint32_t PHASE_MS = 10000;

  inline void apply(int phase) {
    static const char* names[] = {"OUTPUT HIGH", "OUTPUT LOW", "INPUT_PULLUP"};
    for (uint8_t p : PINS) {
      switch (phase) {
        case 0: pinMode(p, OUTPUT); digitalWrite(p, HIGH); break;
        case 1: digitalWrite(p, LOW);                      break;
        case 2: pinMode(p, INPUT_PULLUP);                  break;
      }
    }
    Serial.printf("[pintest] %s\n", names[phase]);
  }

  inline void init() { apply(0); }

  inline void update() {
    static uint32_t t0 = millis();
    static int phase = 0;
    if (millis() - t0 >= PHASE_MS) {
      t0 = millis();
      phase = (phase + 1) % 3;
      apply(phase);
    }
  }

}