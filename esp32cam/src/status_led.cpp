#include "status_led.h"
#include <Arduino.h>

namespace {
  const uint8_t PIN_RED_LED = 33; // AI-Thinker ESP32-CAM onboard red LED
  const uint8_t LED_ON      = LOW;  // Active-LOW
  const uint8_t LED_OFF     = HIGH;

  const unsigned long NORMAL_INTERVAL_MS = 10000; // 10s (change to 60000 for 1 min)
  const unsigned long FAULT_INTERVAL_MS  = 10000; // 10s when any sensor is missing
  const unsigned long BLINK_ON_MS        = 100;
  const unsigned long BLINK_GAP_MS       = 150;

  enum class State { IDLE, BLINK1_ON, BLINK1_OFF, BLINK2_ON };

  State state = State::IDLE;
  bool sensorFault = false;
  unsigned long lastCycleStart = 0;
  unsigned long stateTimestamp = 0;
}

void StatusLed::init() {
  pinMode(PIN_RED_LED, OUTPUT);
  digitalWrite(PIN_RED_LED, LED_OFF);
  lastCycleStart = millis();
  state = State::IDLE;
}

void StatusLed::blink(int count, int onMs, int offMs) {
  digitalWrite(PIN_RED_LED, LED_OFF);

  for (int i = 0; i < count; i++) {
    digitalWrite(PIN_RED_LED, LED_ON);
    delay(onMs);
    digitalWrite(PIN_RED_LED, LED_OFF);
    if (i < count - 1) {
      delay(offMs);
    }
  }

  lastCycleStart = millis();
  state = State::IDLE;
}

void StatusLed::setSensorFault(bool hasFault) {
  sensorFault = hasFault;
}

void StatusLed::update() {
  unsigned long now = millis();

  switch (state) {
    case State::IDLE: {
      unsigned long interval = sensorFault ? FAULT_INTERVAL_MS : NORMAL_INTERVAL_MS;
      if (now - lastCycleStart >= interval) {
        lastCycleStart = now;
        stateTimestamp = now;
        digitalWrite(PIN_RED_LED, LED_ON);
        state = State::BLINK1_ON;
      }
      break;
    }

    case State::BLINK1_ON:
      if (now - stateTimestamp >= BLINK_ON_MS) {
        digitalWrite(PIN_RED_LED, LED_OFF);
        stateTimestamp = now;
        state = sensorFault ? State::BLINK1_OFF : State::IDLE;
      }
      break;

    case State::BLINK1_OFF:
      if (now - stateTimestamp >= BLINK_GAP_MS) {
        digitalWrite(PIN_RED_LED, LED_ON);
        stateTimestamp = now;
        state = State::BLINK2_ON;
      }
      break;

    case State::BLINK2_ON:
      if (now - stateTimestamp >= BLINK_ON_MS) {
        digitalWrite(PIN_RED_LED, LED_OFF);
        state = State::IDLE;
      }
      break;
  }
}