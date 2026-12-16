#include <Arduino.h>
#include "console_logger.h"
#include "network_manager.h"
#include "sensors.h"
#include "http_service.h"
#include "status_led.h"

const unsigned long LOG_INTERVAL_MS = 1000;
unsigned long lastLogTime = 0;

void setup() {
  ConsoleLogger::init(115200);
  ConsoleLogger::printBanner();

  StatusLed::init(); // Keep status LED off during boot

  Serial.println("[Boot] Pausing 5s before Wi-Fi initialization...");
  delay(5000);

  NetworkManager::init();

  Serial.println("[Boot] Wi-Fi ready. Pausing 10s before sensor init...");
  delay(10000);

  Sensors::init();
  HttpService::init();
  if (Sensors::isInaReady()) {
    Serial.println("[Boot] INA226 OK — signaling ready (status LED x2)...");
    StatusLed::blink(2);
  } else {
    Serial.println("[Boot] INA226 FAILED — signaling error (status LED x5)...");
    StatusLed::blink(5);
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
}