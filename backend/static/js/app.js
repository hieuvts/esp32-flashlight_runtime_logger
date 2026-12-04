// Empty baseURL uses the current origin (works on localhost, LAN IP, or Tailscale)
const baseURL = '';

function formatDuration(totalSec) {
  const h = Math.floor(totalSec / 3600);
  const m = Math.floor((totalSec % 3600) / 60);
  const s = Math.floor(totalSec % 60);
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

class TelemetryApp {
  constructor() {
    this.chart = new TelemetryChart('telemetryChart');
    this.pollInterval = null;
    this.activeRunId = null;

    // DOM Elements
    this.runSelect = document.getElementById('runSelect');
    this.refreshBtn = document.getElementById('refreshBtn');
    this.liveBadge = document.getElementById('liveBadge');
    this.runTitle = document.getElementById('runTitle');
    this.runDetails = document.getElementById('runDetails');

    this.statVoltage = document.getElementById('statVoltage');
    this.statCurrent = document.getElementById('statCurrent');
    this.statCapacity = document.getElementById('statCapacity');
    this.statEnergy = document.getElementById('statEnergy');
    this.statLux = document.getElementById('statLux');
    this.statTemp = document.getElementById('statTemp');
    this.statDuration = document.getElementById('statDuration');

    this.bindEvents();
    this.loadRuns();
  }

  bindEvents() {
    this.runSelect.addEventListener('change', (e) => this.switchRun(e.target.value));
    this.refreshBtn.addEventListener('click', () => this.loadRuns());
  }

  async loadRuns() {
    try {
      const res = await fetch(`${baseURL}/api/runs`);
      if (!res.ok) throw new Error(`HTTP ${res.status}`);
      const runs = await res.json();

      this.runSelect.innerHTML = '';
      if (!runs || runs.length === 0) {
        this.runSelect.innerHTML = '<option value="">No runs found</option>';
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

    await this.fetchRunData();
    this.pollInterval = setInterval(() => this.fetchRunData(), 2000);
  }

  async fetchRunData() {
    if (!this.activeRunId) return;

    try {
      const res = await fetch(`${baseURL}/api/runs/${this.activeRunId}/data`);
      if (!res.ok) return;

      const { run, readings } = await res.json();
      this.renderHeader(run);

      if (!readings || readings.length === 0) {
        this.chart.reset();
        this.clearStats();
        return;
      }

      const labels = [];
      const voltage = [];
      const current = [];
      const temp = [];
      const lux = [];
      let peakTemp = -Infinity;

      readings.forEach((item) => {
        const elapsedSec = item.timestamp - run.started_at;
        labels.push(formatDuration(Math.max(0, elapsedSec)));

        voltage.push(item.voltage_v);
        current.push(item.current_ma);
        temp.push(item.temp_c);
        lux.push(item.lux);

        if (item.temp_c !== null && item.temp_c !== undefined && item.temp_c > peakTemp) {
          peakTemp = item.temp_c;
        }
      });

      const latest = readings[readings.length - 1];
      this.renderStats(latest, peakTemp, run.started_at);
      this.chart.update(labels, { voltage, current, temp, lux });

      if (run.ended_at !== null) {
        clearInterval(this.pollInterval);
      }
    } catch (err) {
      console.error('Error fetching run data:', err);
    }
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

    if (latest.temp_c !== null && latest.temp_c !== undefined) {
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