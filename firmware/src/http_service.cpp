#include "http_service.h"
#include "sensors.h"
#include <WiFi.h>
#include <HTTPClient.h>
#include <ArduinoJson.h>
#include <deque>
#include "secrets.h"

#ifndef BACKEND_URL
#error "BACKEND_URL must be defined in include/secrets.h (see secrets.h.example)"
#endif

namespace {
  const unsigned long OFFLINE_COOLDOWN_MS = 5000;
  const unsigned long NO_RUN_COOLDOWN_MS  = 2000;
  const uint16_t HTTP_TIMEOUT_MS          = 400;
  const size_t MAX_BUFFER_CAPACITY        = 1800; // ~30 minutes at 1 Hz (~36 KB RAM)
  const size_t MAX_DRAIN_PER_CYCLE        = 5;    // Catch-up rate: send up to 5 buffered items/sec

  enum class PostResult { OK, RUN_CHANGED, NO_ACTIVE_RUN, FAILED };

  std::deque<TelemetrySnapshot> buffer;
  unsigned long nextHttpAttempt = 0;
  bool serverOnline             = true;
  int64_t activeRunId           = 0;
  int64_t activeRunStartedAt    = 0;

  PostResult postSingleReading(const TelemetrySnapshot& data) {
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
    http.setConnectTimeout(HTTP_TIMEOUT_MS); // Max wait to open TCP connection (e.g. backend PC offline/unreachable)
    http.setTimeout(HTTP_TIMEOUT_MS);        // Max wait for HTTP response data after TCP connection succeeds
    http.begin(BACKEND_URL);
    http.addHeader("Content-Type", "application/json");

    int httpCode = http.POST(jsonPayload);
    String responseBody = (httpCode == 201) ? http.getString() : String();
    http.end();

    if (httpCode == 201) {
      serverOnline = true;
      nextHttpAttempt = 0;

      JsonDocument respDoc;
      if (deserializeJson(respDoc, responseBody) == DeserializationError::Ok) {
        int64_t respRunId     = respDoc["run_id"] | (int64_t)0;
        int64_t respStartedAt = respDoc["run_started_at"] | (int64_t)0;
        if (respRunId > 0) {
          bool switched = (activeRunId != 0) &&
                          (respRunId != activeRunId || respStartedAt != activeRunStartedAt);
          activeRunId        = respRunId;
          activeRunStartedAt = respStartedAt;
          if (switched) {
            Serial.printf("[HTTP] Switched to run #%lld — resetting mAh/mWh accumulators.\n",
                          (long long)activeRunId);
            return PostResult::RUN_CHANGED;
          }
        }
      }
      return PostResult::OK;
    } else if (httpCode == 409) {
      serverOnline = true; // Server alive, but no active run started
      activeRunId = 0;
      activeRunStartedAt = 0;
      nextHttpAttempt = millis() + NO_RUN_COOLDOWN_MS;
      static unsigned long lastWarn = 0;
      if (millis() - lastWarn > 5000) {
        Serial.println("[HTTP] 409: Waiting for run to start on backend.");
        lastWarn = millis();
      }
      return PostResult::NO_ACTIVE_RUN;
    } else {
      serverOnline = false;
      nextHttpAttempt = millis() + OFFLINE_COOLDOWN_MS;
      Serial.printf("[HTTP] Connection failed (%d). Backing off for 5s (Buffered: %u)...\n",
                    httpCode, buffer.size());
      return PostResult::FAILED;
    }
  }
}

void HttpService::init() {
  buffer.clear();
  nextHttpAttempt = 0;
  serverOnline = true;
  activeRunId = 0;
  activeRunStartedAt = 0;
}

bool HttpService::isServerOnline() {
  return serverOnline;
}

bool HttpService::isBackingOff() {
  return !serverOnline && millis() < nextHttpAttempt;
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
    return; // In offline or idle (409) cooldown
  }

  // Drain multiple readings per cycle to catch up if we accumulated a backlog
  size_t sentCount = 0;
  while (!buffer.empty() && sentCount < MAX_DRAIN_PER_CYCLE) {
    TelemetrySnapshot item = buffer.front();
    PostResult result = postSingleReading(item);

    if (result == PostResult::OK) {
      buffer.pop_front();
      sentCount++;
    } else if (result == PostResult::RUN_CHANGED) {
      Sensors::resetAccumulators();
      buffer.clear();
      sentCount++;
      break;
    } else if (result == PostResult::NO_ACTIVE_RUN) {
      Sensors::resetAccumulators();
      buffer.clear();
      break;
    } else {
      break; // Stop draining on server/network failure
    }
  }

  if (sentCount > 1) {
    Serial.printf("[HTTP] Flushed %u buffered readings. Remaining in queue: %u\n",
                  sentCount, buffer.size());
  }
}