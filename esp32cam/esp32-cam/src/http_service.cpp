#include "http_service.h"
#include <WiFi.h>
#include <HTTPClient.h>
#include <ArduinoJson.h>
#include <deque>
#include "secrets.h"

#ifndef BACKEND_URL
#define BACKEND_URL "http://:8080/api/readings"
#endif

namespace {
  const unsigned long OFFLINE_COOLDOWN_MS = 5000;
  const uint16_t HTTP_TIMEOUT_MS          = 600;
  const size_t MAX_BUFFER_CAPACITY        = 1800; // ~30 minutes at 1 Hz (~36 KB RAM)
  const size_t MAX_DRAIN_PER_CYCLE        = 5;    // Catch-up rate: send up to 5 buffered items/sec

  std::deque<TelemetrySnapshot> buffer;
  unsigned long nextHttpAttempt = 0;
  bool serverOnline             = true;

  bool postSingleReading(const TelemetrySnapshot& data) {
    JsonDocument doc;
    doc["timestamp"] = data.timestamp;

    if (data.has_lux)      doc["lux"] = data.lux;
    else                   doc["lux"] = nullptr;

    if (data.has_temp)     doc["temp_c"] = data.temp_c;
    else                   doc["temp_c"] = nullptr;

    if (data.has_voltage)  doc["voltage_v"] = data.voltage_v;
    else                   doc["voltage_v"] = nullptr;

    if (data.has_current) {
      doc["current_ma"]   = data.current_ma;
      doc["capacity_mah"] = data.capacity_mah;
      doc["energy_mwh"]   = data.energy_mwh;
    } else {
      doc["current_ma"]   = nullptr;
      doc["capacity_mah"] = nullptr;
      doc["energy_mwh"]   = nullptr;
    }

    String jsonPayload;
    serializeJson(doc, jsonPayload);

    HTTPClient http;
    http.begin(BACKEND_URL);
    http.addHeader("Content-Type", "application/json");
    http.setTimeout(HTTP_TIMEOUT_MS);

    int httpCode = http.POST(jsonPayload);
    http.end();

    if (httpCode == 201) {
      serverOnline = true;
      nextHttpAttempt = 0;
      return true; // Success
    } else if (httpCode == 409) {
      serverOnline = true; // Server alive, but no active run started
      nextHttpAttempt = 0;
      static unsigned long lastWarn = 0;
      if (millis() - lastWarn > 5000) {
        Serial.println("[HTTP] 409: Waiting for run to start on backend.");
        lastWarn = millis();
      }
      return false; // Retain in buffer until a run is started
    } else {
      serverOnline = false;
      nextHttpAttempt = millis() + OFFLINE_COOLDOWN_MS;
      Serial.printf("[HTTP] Connection failed (%d). Backing off for 5s (Buffered: %u)...\n", 
                    httpCode, buffer.size());
      return false;
    }
  }
}

void HttpService::init() {
  buffer.clear();
}

bool HttpService::isServerOnline() {
  return serverOnline;
}

bool HttpService::isBackingOff() {
  return millis() < nextHttpAttempt;
}

size_t HttpService::getQueueSize() {
  return buffer.size();
}

void HttpService::enqueue(const TelemetrySnapshot& data) {
  // If buffer overflows, drop oldest reading to preserve fresh data
  if (buffer.size() >= MAX_BUFFER_CAPACITY) {
    buffer.pop_front();
  }
  buffer.push_back(data);
}

void HttpService::processQueue() {
  if (WiFi.status() != WL_CONNECTED || buffer.empty()) {
    return;
  }

  if (millis() < nextHttpAttempt) {
    return; // Server in offline cooldown
  }

  // Drain multiple readings per cycle to catch up if we accumulated a backlog
  size_t sentCount = 0;
  while (!buffer.empty() && sentCount < MAX_DRAIN_PER_CYCLE) {
    TelemetrySnapshot item = buffer.front();

    if (postSingleReading(item)) {
      buffer.pop_front();
      sentCount++;
    } else {
      break; // Stop draining if sending failed or 409 encountered
    }
  }

  if (sentCount > 1) {
    Serial.printf("[HTTP] Flushed %u buffered readings. Remaining in queue: %u\n", 
                  sentCount, buffer.size());
  }
}