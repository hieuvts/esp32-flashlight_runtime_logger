#include "console_logger.h"

void ConsoleLogger::init(unsigned long baud) {
  Serial.begin(baud);
  delay(500);
}

void ConsoleLogger::printBanner() {
  Serial.println("\n==========================================");
  Serial.println("   Flashlight ESP32 Telemetry Logger      ");
  Serial.println("==========================================");
}

void ConsoleLogger::log(const TelemetrySnapshot& data, bool isBackingOff) {
  Serial.printf("[LOCAL] V: %.3fV | I: %.2fmA | Lux: %.1flx | Temp: %.1fC | Cap: %.3fmAh%s\n",
                data.voltage_v,
                data.current_ma,
                data.lux,
                data.temp_c,
                data.capacity_mah,
                isBackingOff ? " [Server Offline Cooldown]" : "");
}