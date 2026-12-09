#include "network_manager.h"
#include <WiFi.h>
#include <ArduinoOTA.h>
#include <time.h>
#include "secrets.h"

void NetworkManager::init() {
  Serial.printf("[WiFi] Connecting to %s", WIFI_SSID);
  WiFi.mode(WIFI_STA);
  WiFi.begin(WIFI_SSID, WIFI_PASS);

  unsigned long start = millis();
  while (WiFi.status() != WL_CONNECTED && millis() - start < 15000) {
    delay(500);
    Serial.print(".");
  }

  if (WiFi.status() == WL_CONNECTED) {
    Serial.printf("\n[WiFi] Connected! IP: %s\n", WiFi.localIP().toString().c_str());
    
    configTime(0, 0, "pool.ntp.org", "time.google.com");
    Serial.print("[NTP] Waiting for time sync");

    // Wait up to 3 seconds for NTP lock
    time_t now = time(nullptr);
    unsigned long startWait = millis();
    while (now < 1700000000 && millis() - startWait < 3000) {
      delay(250);
      Serial.print(".");
      now = time(nullptr);
    }

    if (now >= 1700000000) {
      Serial.printf("\n[NTP] Time synchronized! Epoch: %ld\n", (long)now);
    } else {
      Serial.println("\n[NTP] Warning: Sync timed out. Fallback to server time active.");
    }
  } else {
    Serial.println("\n[WiFi] Connection timeout. Retrying in background.");
  }

  ArduinoOTA.setHostname("esp32cam-flashlight");
  ArduinoOTA.onStart([]() { Serial.println("[OTA] Firmware update starting..."); });
  ArduinoOTA.onEnd([]()   { Serial.println("\n[OTA] Update complete. Rebooting..."); });
  ArduinoOTA.onError([](ota_error_t error) { Serial.printf("[OTA] Error[%u]\n", error); });
  ArduinoOTA.begin();
  Serial.println("[OTA] Service ready.");
}

void NetworkManager::update() {
  ArduinoOTA.handle();

  static unsigned long lastReconnectAttempt = 0;
  const unsigned long RECONNECT_INTERVAL_MS = 10000;

  if (WiFi.status() != WL_CONNECTED) {
    unsigned long now = millis();
    if (now - lastReconnectAttempt >= RECONNECT_INTERVAL_MS) {
      lastReconnectAttempt = now;
      Serial.println("[WiFi] Disconnected — attempting reconnect...");
      WiFi.reconnect();
    }
  }
}