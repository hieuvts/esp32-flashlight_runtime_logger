#include <Arduino.h>
#include "console_logger.h"
#include "network_manager.h"
#include "sensors.h"
#include "http_service.h"
#include "status_led.h"
#include "pintest.h"

#define PIN_FLASH_LED 4

const unsigned long LOG_INTERVAL_MS = 1000;
unsigned long lastLogTime = 0;

void flashReadySignal() {
  pinMode(PIN_FLASH_LED, OUTPUT);
  digitalWrite(PIN_FLASH_LED, LOW);

  Serial.println("[Boot] Signaling ready (flash x2)...");

  digitalWrite(PIN_FLASH_LED, HIGH);
  delay(120);
  digitalWrite(PIN_FLASH_LED, LOW);
  delay(150);

  digitalWrite(PIN_FLASH_LED, HIGH);
  delay(120);
  digitalWrite(PIN_FLASH_LED, LOW);
}

void flashLed(int count, int onMs = 120, int offMs = 150) {
  pinMode(PIN_FLASH_LED, OUTPUT);
  digitalWrite(PIN_FLASH_LED, LOW);

  for (int i = 0; i < count; i++) {
    digitalWrite(PIN_FLASH_LED, HIGH);
    delay(onMs);
    digitalWrite(PIN_FLASH_LED, LOW);
    if (i < count - 1) {
      delay(offMs);
    }
  }
}

void setup() {
  ConsoleLogger::init(115200);
  ConsoleLogger::printBanner();

  StatusLed::init(); // Keep red LED off during boot

  Serial.println("[Boot] Pausing 5s before Wi-Fi initialization...");
  delay(5000);

  NetworkManager::init();

  Serial.println("[Boot] Wi-Fi ready. Pausing 10s before signal...");
  delay(10000);

  flashReadySignal();

  Sensors::init();
  HttpService::init();
  // PinTest::init();
  if (Sensors::isInaReady()) {
    Serial.println("[Boot] INA226 OK — signaling ready (flash x2)...");
    flashLed(2);
  } else {
    Serial.println("[Boot] INA226 FAILED — signaling error (flash x5)...");
    flashLed(5);
  }

  lastLogTime = millis();
  Serial.println("\n[Boot] Telemetry logging active!\n");
}

void loop() {
  NetworkManager::update();
  Sensors::update();
  HttpService::processQueue();
  StatusLed::update();

  unsigned long now = millis();
  if (now - lastLogTime >= LOG_INTERVAL_MS) {
    lastLogTime = now;

    TelemetrySnapshot snapshot = Sensors::getSnapshot();

    // Guard: Ignore if timestamp is valid but identical to the previous cycle
    static int64_t lastQueuedEpoch = 0;
    if (snapshot.timestamp > 0 && snapshot.timestamp == lastQueuedEpoch) {
      return; 
    }
    if (snapshot.timestamp > 0) {
      lastQueuedEpoch = snapshot.timestamp;
    }

    bool missingSensor = !(snapshot.has_voltage && snapshot.has_current &&
                           snapshot.has_lux && snapshot.has_temp);
    StatusLed::setSensorFault(missingSensor);

    ConsoleLogger::log(snapshot, HttpService::isBackingOff());
    HttpService::enqueue(snapshot);
  }
  // PinTest::update();
}