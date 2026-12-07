// Empty baseURL uses the current origin (works on localhost, LAN IP, or Tailscale)
const baseURL = '';

function formatDuration(totalSec) {
  const safe = Math.max(0, Math.floor(totalSec));
  const h = Math.floor(safe / 3600);
  const m = Math.floor((safe % 3600) / 60);
  const s = safe % 60;
  if (h > 0) {
    return `${String(h).padStart(2, '0')}:${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`;
  }
  return `${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`;
}

function fmtVal(val, decimals, unit) {
  if (val === null || val === undefined || !Number.isFinite(val)) {
    return `-- ${unit}`;
  }
  return `${val.toFixed(decimals)} ${unit}`;
}

function isValidNum(val) {
  return val !== null && val !== undefined && Number.isFinite(val);
}

// Aggregates raw 1 Hz readings into fixed time-interval buckets using arithmetic mean
function bucketReadings(readings, startedAt, intervalSec) {
  if (intervalSec <= 1) {
    return readings.map((r) => ({
      x: Math.max(0, r.timestamp - startedAt),
      voltage_v: isValidNum(r.voltage_v) ? r.voltage_v : null,
      current_ma: isValidNum(r.current_ma) ? r.current_ma : null,
      temp_c: isValidNum(r.temp_c) ? r.temp_c : null,
      lux: isValidNum(r.lux) ? r.lux : null
    }));
  }

  const buckets = new Map();
  for (const r of readings) {
    const elapsed = Math.max(0, r.timestamp - startedAt);
    const key = Math.floor(elapsed / intervalSec);
    let b = buckets.get(key);
    if (!b) {
      b = {
        x: key * intervalSec,
        vSum: 0, vCnt: 0,
        iSum: 0, iCnt: 0,
        tSum: 0, tCnt: 0,
        lSum: 0, lCnt: 0
      };
      buckets.set(key, b);
    }
    if (isValidNum(r.voltage_v)) { b.vSum += r.voltage_v; b.vCnt++; }
    if (isValidNum(r.current_ma)) { b.iSum += r.current_ma; b.iCnt++; }
    if (isValidNum(r.temp_c)) { b.tSum += r.temp_c; b.tCnt++; }
    if (isValidNum(r.lux)) { b.lSum += r.lux; b.lCnt++; }
  }

  const result = [];
  for (const b of buckets.values()) {
    result.push({
      x: b.x,
      voltage_v: b.vCnt > 0 ? b.vSum / b.vCnt : null,
      current_ma: b.iCnt > 0 ? b.iSum / b.iCnt : null,
      temp_c: b.tCnt > 0 ? b.tSum / b.tCnt : null,
      lux: b.lCnt > 0 ? b.lSum / b.lCnt : null
    });
  }
  return result;
}

// Centered time-window moving average for a single [{ x, y }] series
function smoothSeries(points, windowSec) {
  if (windowSec <= 0 || points.length < 3) return points;

  const half = windowSec / 2;
  const out = new Array(points.length);
  let left = 0;
  let right = 0;
  let sum = 0;
  let count = 0;

  for (let i = 0; i < points.length; i++) {
    const centerX = points[i].x;

    while (right < points.length && points[right].x <= centerX + half) {
      if (isValidNum(points[right].y)) {
        sum += points[right].y;
        count++;
      }
      right++;
    }

    while (left < right && points[left].x < centerX - half) {
      if (isValidNum(points[left].y)) {
        sum -= points[left].y;
        count--;
      }
      left++;
    }

    out[i] = {
      x: centerX,
      y: isValidNum(points[i].y) && count > 0 ? sum / count : null
    };
  }
  return out;
}

class TelemetryApp {
  constructor() {
    this.pollInterval = null;
    this.activeRunId = null;
    this.currentRun = null;
    this.rawReadings = [];
    this.lastTimestamp = 0;
    this.peakTemp = -Infinity;

    // DOM Elements
    this.runSelect = document.getElementById('runSelect');
    this.refreshBtn = document.getElementById('refreshBtn');
    this.liveBadge = document.getElementById('liveBadge');
    this.runTitle = document.getElementById('runTitle');
    this.runDetails = document.getElementById('runDetails');

    this.intervalSelect = document.getElementById('intervalSelect');
    this.smoothSelect = document.getElementById('smoothSelect');
    this.resetZoomBtn = document.getElementById('resetZoomBtn');
    this.exportCsvBtn = document.getElementById('exportCsvBtn');

    this.statVoltage = document.getElementById('statVoltage');
    this.statCurrent = document.getElementById('statCurrent');
    this.statCapacity = document.getElementById('statCapacity');
    this.statEnergy = document.getElementById('statEnergy');
    this.statLux = document.getElementById('statLux');
    this.statTemp = document.getElementById('statTemp');
    this.statDuration = document.getElementById('statDuration');

    this.chart = new TelemetryChart('telemetryChart', {
      onZoomStateChange: (zoomed) => {
        this.resetZoomBtn.disabled = !zoomed;
        this.resetZoomBtn.classList.toggle('btn-active', zoomed);
      }
    });

    this.bindEvents();
    this.loadRuns();
  }

  bindEvents() {
    this.runSelect.addEventListener('change', (e) => this.switchRun(e.target.value));
    this.refreshBtn.addEventListener('click', () => this.loadRuns());
    this.intervalSelect.addEventListener('change', () => this.renderChart());
    this.smoothSelect.addEventListener('change', () => this.renderChart());
    this.resetZoomBtn.addEventListener('click', () => this.chart.resetZoom());
    this.exportCsvBtn.addEventListener('click', () => this.exportCsv());
  }

  async loadRuns() {
    try {
      const res = await fetch(`${baseURL}/api/runs`);
      if (!res.ok) throw new Error(`HTTP ${res.status}`);
      const runs = await res.json();

      this.runSelect.innerHTML = '';
      if (!runs || runs.length === 0) {
        this.runSelect.innerHTML = '<option value="">No runs found</option>';
        this.currentRun = null;
        this.rawReadings = [];
        this.chart.reset();
        this.clearStats();
        return;
      }

      runs.forEach((r) => {
        const opt = document.createElement('option');
        opt.value = r.id;
        const status = r.ended_at === null ? '● LIVE' : 'ended';
        opt.textContent = `#${r.id} - ${r.name || 'Untitled'} (${status})`;
        this.runSelect.appendChild(opt);
      });

      const stillExists = runs.some((r) => String(r.id) === String(this.activeRunId));
      if (!this.activeRunId || !stillExists) {
        this.activeRunId = runs[0].id;
      }
      this.runSelect.value = this.activeRunId;
      this.switchRun(this.activeRunId);
    } catch (err) {
      console.error('Failed to load runs:', err);
    }
  }

  async switchRun(runId) {
    this.activeRunId = runId;
    clearInterval(this.pollInterval);

    this.currentRun = null;
    this.rawReadings = [];
    this.lastTimestamp = 0;
    this.peakTemp = -Infinity;
    this.chart.resetZoom();

    await this.fetchRunData(false);
    if (this.currentRun && this.currentRun.ended_at === null) {
      this.pollInterval = setInterval(() => this.fetchRunData(true), 2000);
    }
  }

  async fetchRunData(incremental = false) {
    if (!this.activeRunId) return;

    try {
      const sinceQuery = incremental && this.lastTimestamp > 0 ? `?since=${this.lastTimestamp}` : '';
      const res = await fetch(`${baseURL}/api/runs/${this.activeRunId}/data${sinceQuery}`);
      if (!res.ok) return;

      const { run, readings } = await res.json();
      this.currentRun = run;
      this.renderHeader(run);

      let added = 0;
      if (Array.isArray(readings) && readings.length > 0) {
        for (const item of readings) {
          if (item.timestamp > this.lastTimestamp) {
            this.rawReadings.push(item);
            this.lastTimestamp = item.timestamp;
            if (isValidNum(item.temp_c) && item.temp_c > this.peakTemp) {
              this.peakTemp = item.temp_c;
            }
            added++;
          }
        }
      }

      if (this.rawReadings.length === 0) {
        this.chart.reset();
        this.clearStats();
      } else if (!incremental || added > 0) {
        const latest = this.rawReadings[this.rawReadings.length - 1];
        this.renderStats(latest, this.peakTemp, run.started_at);
        this.renderChart();
      }

      if (run.ended_at !== null) {
        clearInterval(this.pollInterval);
      }
    } catch (err) {
      console.error('Error fetching run data:', err);
    }
  }

  renderChart() {
    if (!this.currentRun || this.rawReadings.length === 0) {
      this.chart.reset();
      return;
    }

    const intervalSec = Number(this.intervalSelect.value) || 1;
    const smoothSec = Number(this.smoothSelect.value) || 0;
    const bucketed = bucketReadings(this.rawReadings, this.currentRun.started_at, intervalSec);

    const voltage = smoothSeries(bucketed.map((p) => ({ x: p.x, y: p.voltage_v })), smoothSec);
    const current = smoothSeries(bucketed.map((p) => ({ x: p.x, y: p.current_ma })), smoothSec);
    const temp = smoothSeries(bucketed.map((p) => ({ x: p.x, y: p.temp_c })), smoothSec);
    const lux = smoothSeries(bucketed.map((p) => ({ x: p.x, y: p.lux })), smoothSec);

    const maxElapsedSec = bucketed.length > 0 ? bucketed[bucketed.length - 1].x : 60;

    this.chart.update(
      { voltage, current, temp, lux },
      { smoothEnabled: smoothSec > 0, maxElapsedSec }
    );
  }

  exportCsv() {
    if (!this.currentRun || this.rawReadings.length === 0) return;

    const header = 'timestamp,elapsed_sec,voltage_v,current_ma,capacity_mah,energy_mwh,lux,temp_c';
    const lines = this.rawReadings.map((r) => [
      r.timestamp,
      Math.max(0, r.timestamp - this.currentRun.started_at),
      r.voltage_v ?? '',
      r.current_ma ?? '',
      r.capacity_mah ?? '',
      r.energy_mwh ?? '',
      r.lux ?? '',
      r.temp_c ?? ''
    ].join(','));

    const blob = new Blob([[header, ...lines].join('\n')], { type: 'text/csv;charset=utf-8;' });
    const url = URL.createObjectURL(blob);
    const slug = (this.currentRun.name || 'run').toLowerCase().replace(/[^a-z0-9]+/g, '_');

    const a = document.createElement('a');
    a.href = url;
    a.download = `run_${this.currentRun.id}_${slug}.csv`;
    a.click();
    URL.revokeObjectURL(url);
  }

  renderHeader(run) {
    this.runTitle.textContent = `Run #${run.id} — ${run.name || 'Untitled'}`;
    this.runDetails.textContent = `${run.flashlight || 'Flashlight'} | ${run.battery || 'Battery'} | Mode: ${run.mode_label || 'Default'}`;

    if (run.ended_at === null) {
      this.liveBadge.textContent = '● LIVE';
      this.liveBadge.className = 'status-badge badge-live';
    } else {
      this.liveBadge.textContent = 'STOPPED';
      this.liveBadge.className = 'status-badge badge-ended';
    }
  }

  renderStats(latest, peakTemp, startedAt) {
    this.statVoltage.textContent = fmtVal(latest.voltage_v, 3, 'V');
    this.statCurrent.textContent = fmtVal(latest.current_ma, 2, 'mA');
    this.statCapacity.textContent = fmtVal(latest.capacity_mah, 2, 'mAh');
    this.statEnergy.textContent = fmtVal(latest.energy_mwh, 2, 'mWh');
    this.statLux.textContent = fmtVal(latest.lux, 1, 'lx');

    if (isValidNum(latest.temp_c)) {
      const peakStr = peakTemp !== -Infinity ? ` (${peakTemp.toFixed(1)}°)` : '';
      this.statTemp.textContent = `${latest.temp_c.toFixed(1)} °C${peakStr}`;
    } else {
      this.statTemp.textContent = '-- °C';
    }

    this.statDuration.textContent = formatDuration(Math.max(0, latest.timestamp - startedAt));
  }

  clearStats() {
    this.statVoltage.textContent = '-- V';
    this.statCurrent.textContent = '-- mA';
    this.statCapacity.textContent = '-- mAh';
    this.statEnergy.textContent = '-- mWh';
    this.statLux.textContent = '-- lx';
    this.statTemp.textContent = '-- °C';
    this.statDuration.textContent = '00:00';
  }
}

document.addEventListener('DOMContentLoaded', () => {
  new TelemetryApp();
});