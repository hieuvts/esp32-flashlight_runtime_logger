package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"math/rand/v2"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// Simulator defaults (edit here or override via CLI flags, e.g. -interval 200ms -count 60)
const (
	defaultURL          = "http://localhost:8080/api/readings"
	defaultInterval     = 1 * time.Second
	defaultCount        = 0     // 0 = run until Ctrl+C
	defaultCurrentMA    = 450.0 // Nominal flashlight current (mA)
	defaultStartVoltage = 4.20  // Starting battery voltage (V)
)

type readingPayload struct {
	Timestamp   int64   `json:"timestamp"`
	Lux         float64 `json:"lux"`
	TempC       float64 `json:"temp_c"`
	VoltageV    float64 `json:"voltage_v"`
	CurrentMA   float64 `json:"current_ma"`
	CapacityMAh float64 `json:"capacity_mah"`
	EnergyMWh   float64 `json:"energy_mwh"`
}

type ingestResponse struct {
	Status       string `json:"status"`
	RunID        int64  `json:"run_id"`
	RunStartedAt int64  `json:"run_started_at"`
}

func roundTo(val float64, decimals int) float64 {
	p := math.Pow(10, float64(decimals))
	return math.Round(val*p) / p
}

func main() {
	url := flag.String("url", defaultURL, "Backend readings endpoint URL")
	interval := flag.Duration("interval", defaultInterval, "Send interval (e.g. 1s, 200ms for fast-forward)")
	count := flag.Int("count", defaultCount, "Number of accepted readings to send (0 = run until Ctrl+C)")
	baseCurrent := flag.Float64("current", defaultCurrentMA, "Nominal flashlight current in mA")
	startVoltage := flag.Float64("start-v", defaultStartVoltage, "Starting battery voltage in V")
	flag.Parse()

	if *interval <= 0 {
		fmt.Fprintln(os.Stderr, "interval must be > 0")
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	client := &http.Client{Timeout: 2 * time.Second}
	fmt.Printf("[SIM] Posting to %s every %s (Ctrl+C to stop)\n", *url, *interval)

	var (
		sentOK             int
		elapsedSec         int64
		lastSentTS         int64
		capacityMAh        float64
		energyMWh          float64
		activeRunID        int64
		activeRunStartedAt int64
		lastIdleLog        time.Time
	)

	resetState := func() {
		elapsedSec = 0
		lastSentTS = 0
		capacityMAh = 0
		energyMWh = 0
	}

	ticker := time.NewTicker(*interval)
	defer ticker.Stop()

	for {
		// Each tick simulates 1 second of 1 Hz ESP32 telemetry (so -interval 200ms acts as 5x fast-forward)
		nowUnix := time.Now().Unix()
		ts := nowUnix
		if lastSentTS > 0 && ts <= lastSentTS {
			ts = lastSentTS + 1
		}

		// Simple realistic Li-ion discharge + thermal warm-up + lux regulation model
		progress := math.Min(1.0, float64(elapsedSec)/3600.0)
		voltage := *startVoltage - (1.15 * progress) - (0.04 * math.Sin(progress*math.Pi)) + (rand.Float64()-0.5)*0.008
		if voltage < 2.80 {
			voltage = 2.80
		}

		tempC := 25.0 + 30.0*(1.0-math.Exp(-float64(elapsedSec)/180.0)) + (rand.Float64()-0.5)*0.15

		// Mild thermal step-down above 48 C
		thermalScale := 1.0
		if tempC > 48.0 {
			thermalScale = math.Max(0.65, 1.0-(tempC-48.0)*0.03)
		}
		currentMA := (*baseCurrent * thermalScale) + (rand.Float64()-0.5)*4.0
		lux := (currentMA * 0.78) + (rand.Float64()-0.5)*3.0

		dtHours := 1.0 / 3600.0
		nextCap := capacityMAh + currentMA*dtHours
		nextEnergy := energyMWh + voltage*currentMA*dtHours

		rec := readingPayload{
			Timestamp:   ts,
			Lux:         roundTo(lux, 1),
			TempC:       roundTo(tempC, 2),
			VoltageV:    roundTo(voltage, 3),
			CurrentMA:   roundTo(currentMA, 2),
			CapacityMAh: roundTo(nextCap, 3),
			EnergyMWh:   roundTo(nextEnergy, 3),
		}

		body, _ := json.Marshal(rec)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, *url, bytes.NewReader(body))
		if err != nil {
			fmt.Fprintf(os.Stderr, "[SIM] Request error: %v\n", err)
			return
		}
		req.Header.Set("Content-Type", "application/json")

		resp, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				fmt.Println("\n[SIM] Stopped.")
				return
			}
			fmt.Printf("[SIM] Backend unreachable: %v\n", err)
		} else {
			var ack ingestResponse
			_ = json.NewDecoder(resp.Body).Decode(&ack)
			resp.Body.Close()

			switch resp.StatusCode {
			case http.StatusCreated:
				if activeRunID != 0 && (ack.RunID != activeRunID || ack.RunStartedAt != activeRunStartedAt) {
					fmt.Printf("[SIM] Switched to Run #%d — resetting simulated mAh/mWh.\n", ack.RunID)
					resetState()
				}
				activeRunID = ack.RunID
				activeRunStartedAt = ack.RunStartedAt

				lastSentTS = ts
				elapsedSec++
				capacityMAh = nextCap
				energyMWh = nextEnergy
				sentOK++

				fmt.Printf("[201 Run #%d | #%d] V: %.3fV | I: %.1fmA | Lux: %.1flx | Temp: %.2fC | Cap: %.3fmAh\n",
					ack.RunID, sentOK, rec.VoltageV, rec.CurrentMA, rec.Lux, rec.TempC, rec.CapacityMAh)

				if *count > 0 && sentOK >= *count {
					fmt.Printf("[SIM] Reached count=%d. Done.\n", *count)
					return
				}

			case http.StatusConflict:
				activeRunID = 0
				activeRunStartedAt = 0
				resetState()
				if time.Since(lastIdleLog) >= 5*time.Second {
					fmt.Println("[409] Waiting for a run to start in the web UI...")
					lastIdleLog = time.Now()
				}

			default:
				fmt.Printf("[SIM] Unexpected HTTP %d\n", resp.StatusCode)
			}
		}

		select {
		case <-ctx.Done():
			fmt.Println("\n[SIM] Stopped.")
			return
		case <-ticker.C:
		}
	}
}
