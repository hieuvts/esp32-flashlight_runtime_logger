#include <Arduino.h>
#include <WiFi.h>
#include <ArduinoOTA.h>
#include <OneWire.h>
#include <DallasTemperature.h>
#include "secrets.h" // Remove this line if using .env + load_env.py

#define ONE_WIRE_BUS 13
#define LED_RED 33

OneWire oneWire(ONE_WIRE_BUS);
DallasTemperature sensors(&oneWire);

unsigned long lastRead = 0;
bool wifiConnected = false;

void blinkLed(int count, int durationMs) {
  for (int i = 0; i < count; i++) {
    digitalWrite(LED_RED, LOW);   // LED ON
    delay(durationMs);
    digitalWrite(LED_RED, HIGH);  // LED OFF
    delay(durationMs);
  }
}

void setup() {
  Serial.begin(115200);
  pinMode(LED_RED, OUTPUT);
  digitalWrite(LED_RED, HIGH);

  sensors.begin();
  sensors.setResolution(12);



  WiFi.mode(WIFI_STA);
  WiFi.disconnect(true);
  delay(100);
  WiFi.setTxPower(WIFI_POWER_8_5dBm); // Cuts TX current spikes on CH340 power

  WiFi.onEvent([](WiFiEvent_t event, WiFiEventInfo_t info) {
    Serial.printf("\n[WiFi] Disconnect reason: %d\n", info.wifi_sta_disconnected.reason);
  }, ARDUINO_EVENT_WIFI_STA_DISCONNECTED);

  Serial.printf("Connecting to [%s] (pass length: %d)", WIFI_SSID, strlen(WIFI_PASS));
  WiFi.begin(WIFI_SSID, WIFI_PASS);

  int tries = 0;
  while (WiFi.status() != WL_CONNECTED && tries < 20) {
    delay(500);
    Serial.print(".");
    tries++;
  }

  if (WiFi.status() == WL_CONNECTED) {
    wifiConnected = true;
    Serial.println("\nConnected!");
    Serial.print("IP Address: ");
    Serial.println(WiFi.localIP());

    ArduinoOTA.setHostname("esp32-cam");
    ArduinoOTA.onStart([]() { Serial.println("OTA Start"); });
    ArduinoOTA.onEnd([]() { Serial.println("\nOTA Complete"); });
    ArduinoOTA.onError([](ota_error_t error) {
      Serial.printf("OTA Error[%u]\n", error);
    });

    ArduinoOTA.begin();
    Serial.println("OTA Ready");
  } else {
    Serial.printf("\nWiFi Failed after 10 tries! Status code: %d\n", WiFi.status());
    blinkLed(3, 250); // 3 distinct blinks to indicate Wi-Fi failure
  }
}

void loop() {
  if (wifiConnected) {
    ArduinoOTA.handle();
  }

  // Read temperature every 5 seconds
  if (millis() - lastRead >= 5000) {
    lastRead = millis();
    sensors.requestTemperatures();
    float tempC = sensors.getTempCByIndex(0);

    blinkLed(1, 50); // Quick single flash for normal sensor read

    if (tempC != DEVICE_DISCONNECTED_C) {
      Serial.printf("Temp: %.2f °C\n", tempC);
    } else {
      Serial.println("zSensor disconnected (-127.00 °C)");
    }
  }
}