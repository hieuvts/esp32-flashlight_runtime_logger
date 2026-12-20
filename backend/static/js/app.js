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
    this.eventSource = null;
    this.sseConnectedOnce = false;
    this.switchToken = 0;
    this.bannerTimer = null;
    this.runs = [];
    this.activeRunId = null;
    this.currentRun = null;
    this.rawReadings = [];
    this.lastTimestamp = 0;
    this.peakTemp = -Infinity;

    // DOM Elements
    this.runSelect = document.getElementById('runSelect');
    this.refreshBtn = document.getElementById('refreshBtn');
    this.newRunBtn = document.getElementById('newRunBtn');
    this.stopRunBtn = document.getElementById('stopRunBtn');
    this.deleteRunBtn = document.getElementById('deleteRunBtn');
    this.liveBadge = document.getElementById('liveBadge');
    this.runTitle = document.getElementById('runTitle');
    this.runDetails = document.getElementById('runDetails');
    this.statusBanner = document.getElementById('statusBanner');

    // Start Run Modal Elements
    this.startRunModal = document.getElementById('startRunModal');
    this.startRunForm = document.getElementById('startRunForm');
    this.activeRunWarning = document.getElementById('activeRunWarning');
    this.closeModalBtn = document.getElementById('closeModalBtn');
    this.cancelModalBtn = document.getElementById('cancelModalBtn');
    this.submitStartRunBtn = document.getElementById('submitStartRunBtn');
    this.inputRunName = document.getElementById('inputRunName');
    this.inputFlashlight = document.getElementById('inputFlashlight');
    this.inputBattery = document.getElementById('inputBattery');
    this.inputMode = document.getElementById('inputMode');
    this.inputAmbientTemp = document.getElementById('inputAmbientTemp');
    this.inputNotes = document.getElementById('inputNotes');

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

    // ESP32 Self-Diagnostics Elements
    this.espBadge = document.getElementById('espBadge');
    this.espIp = document.getElementById('espIp');
    this.mosfetToggleBtn = document.getElementById('mosfetToggleBtn');
    this.espCpu = document.getElementById('espCpu');
    this.espRam = document.getElementById('espRam');
    this.espHeap = document.getElementById('espHeap');
    this.espLoop = document.getElementById('espLoop');
    this.espRssi = document.getElementById('espRssi');
    this.espUptime = document.getElementById('espUptime');
    this.deviceStatus = null;
    this.deviceLastReceivedMs = 0;

    this.chart = new TelemetryChart('telemetryChart', {
      onZoomStateChange: (zoomed) => {
        this.resetZoomBtn.disabled = !zoomed;
        this.resetZoomBtn.classList.toggle('btn-active', zoomed);
      }
    });

    this.bindEvents();
    this.fetchDeviceStatus();
    // Mark ESP32 offline in UI if no heartbeat arrives within 10s
    this.deviceWatchdog = setInterval(() => this.refreshDeviceOnlineBadge(), 3000);
    this.loadRuns().then(() => this.connectEvents());
  }

  bindEvents() {
    this.runSelect.addEventListener('change', (e) => this.switchRun(e.target.value));
    this.refreshBtn.addEventListener('click', () => this.loadRuns());
    this.newRunBtn.addEventListener('click', () => this.openStartModal());
    this.stopRunBtn.addEventListener('click', () => this.stopActiveRun());
    this.deleteRunBtn.addEventListener('click', () => this.deleteSelectedRun());

    this.closeModalBtn.addEventListener('click', () => this.startRunModal.close());
    this.cancelModalBtn.addEventListener('click', () => this.startRunModal.close());
    this.startRunModal.addEventListener('click', (e) => {
      if (e.target === this.startRunModal) this.startRunModal.close();
    });
    this.startRunForm.addEventListener('submit', (e) => this.handleStartRunSubmit(e));

    this.intervalSelect.addEventListener('change', () => this.renderChart());
    this.smoothSelect.addEventListener('change', () => this.renderChart());
    this.resetZoomBtn.addEventListener('click', () => this.chart.resetZoom());
    this.exportCsvBtn.addEventListener('click', () => this.exportCsv());
    if (this.mosfetToggleBtn) {
      this.mosfetToggleBtn.addEventListener('click', () => this.toggleMosfetPower());
    }

    window.addEventListener('beforeunload', () => {
      clearInterval(this.deviceWatchdog);
      if (this.eventSource) {
        this.eventSource.close();
      }
    });
  }

  connectEvents() {
    if (typeof EventSource === 'undefined') return;
    if (this.eventSource) {
      this.eventSource.close();
    }

    const es = new EventSource(`${baseURL}/api/events`);
    this.eventSource = es;

    es.onopen = () => {
      if (this.sseConnectedOnce) {
        // Reconnected after a server restart or brief disconnect: catch up any missed points
        this.fetchRunData(true);
        this.fetchDeviceStatus();
      }
      this.sseConnectedOnce = true;
    };

    es.addEventListener('reading', (e) => {
      try {
        const { run_id: runId, reading } = JSON.parse(e.data);
        if (!reading || String(runId) !== String(this.activeRunId) || !this.currentRun) {
          return;
        }
        if (reading.timestamp > this.lastTimestamp) {
          this.rawReadings.push(reading);
          this.lastTimestamp = reading.timestamp;
          if (isValidNum(reading.temp_c) && reading.temp_c > this.peakTemp) {
            this.peakTemp = reading.temp_c;
          }
          this.renderStats(reading, this.peakTemp, this.currentRun.started_at);
          this.renderChart();
        }
      } catch (err) {
        console.error('Failed to handle SSE reading:', err);
      }
    });

    es.addEventListener('runs_changed', (e) => {
      try {
        const payload = JSON.parse(e.data || '{}');
        if (payload.action === 'started' && payload.run_id) {
          this.activeRunId = payload.run_id;
        } else if (payload.action === 'stopped' && payload.reason === 'lvp') {
          const vStr = isValidNum(payload.voltage_v) ? `${payload.voltage_v.toFixed(3)} V` : 'low voltage';
          const cStr = isValidNum(payload.cutoff_v) ? ` (< ${payload.cutoff_v.toFixed(2)} V)` : '';
          this.showBanner(`LVP cutoff tripped at ${vStr}${cStr} — flashlight turned OFF and run stopped.`, 'error');
        }
      } catch (_) {
        // ignore parse error; still refresh runs list
      }
      this.loadRuns();
    });

    es.addEventListener('device', (e) => {
      try {
        const status = JSON.parse(e.data);
        if (status) {
          this.deviceLastReceivedMs = Date.now();
          this.renderDeviceStatus(status);
        }
      } catch (err) {
        console.error('Failed to handle SSE device status:', err);
      }
    });
  }

  async fetchDeviceStatus() {
    try {
      const res = await fetch(`${baseURL}/api/device`, { cache: 'no-store' });
      if (!res.ok) return;
      const status = await res.json();
      if (status) {
        this.deviceLastReceivedMs = status.online ? Date.now() : 0;
        this.renderDeviceStatus(status);
      }
    } catch (_) {
      // ignore transient network error
    }
  }

  refreshDeviceOnlineBadge() {
    if (!this.espBadge) return;
    const isFresh = this.deviceLastReceivedMs > 0 && (Date.now() - this.deviceLastReceivedMs) <= 10000;
    if (!isFresh && this.deviceStatus && this.deviceStatus.online) {
      this.deviceStatus.online = false;
      this.espBadge.textContent = 'Offline';
      this.espBadge.className = 'status-badge badge-ended';
    }
  }

  renderDeviceStatus(status) {
    this.deviceStatus = status;
    if (!this.espBadge) return;

    if (status.online) {
      this.espBadge.textContent = '● Online';
      this.espBadge.className = 'status-badge badge-live';
    } else {
      this.espBadge.textContent = 'Offline';
      this.espBadge.className = 'status-badge badge-ended';
    }

    this.espIp.textContent = status.ip || '--';

    const m = status.metrics;
    if (this.mosfetToggleBtn) {
      const isOn = Boolean(m && m.mosfet_on === true);
      this.mosfetToggleBtn.textContent = isOn ? '● Load: ON' : 'Load: OFF';
      this.mosfetToggleBtn.classList.toggle('mosfet-on', isOn);
    }
    if (!m) return;

    this.espCpu.textContent = fmtVal(m.cpu_pct, 1, '%');
    this.espRam.textContent = fmtVal(m.ram_used_pct, 1, '%');
    if (isValidNum(m.heap_free_kb) && isValidNum(m.heap_total_kb)) {
      this.espHeap.textContent = `${m.heap_free_kb.toFixed(0)} / ${m.heap_total_kb.toFixed(0)} KB`;
    } else {
      this.espHeap.textContent = fmtVal(m.heap_free_kb, 1, 'KB');
    }
    this.espLoop.textContent = fmtVal(m.loop_time_ms, 0, 'ms');
    this.espRssi.textContent = fmtVal(m.rssi_dbm, 0, 'dBm');
    this.espUptime.textContent = isValidNum(m.uptime_s) ? formatDuration(m.uptime_s) : '--';
  }

  async toggleMosfetPower() {
    if (!this.mosfetToggleBtn) return;
    const currentlyOn = Boolean(this.deviceStatus && this.deviceStatus.metrics && this.deviceStatus.metrics.mosfet_on === true);
    const nextAction = currentlyOn ? 'off' : 'on';

    this.mosfetToggleBtn.disabled = true;
    try {
      const res = await fetch(`${baseURL}/api/device/power`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ action: nextAction })
      });
      if (!res.ok) {
        const msg = await this.readErrorMessage(res);
        this.showBanner(`MOSFET switch failed: ${msg}`, 'error');
        return;
      }
      await this.fetchDeviceStatus();
    } catch (err) {
      console.error('Failed to toggle MOSFET power:', err);
      this.showBanner('Network error while toggling flashlight power.', 'error');
    } finally {
      this.mosfetToggleBtn.disabled = false;
    }
  }

  hasActiveRun() {
    return this.runs.some((r) => r.ended_at === null);
  }

  updateControlStates() {
    const anyActive = this.hasActiveRun();
    const selectedStopped = Boolean(this.currentRun && this.currentRun.ended_at !== null);
    this.stopRunBtn.disabled = !anyActive;
    this.deleteRunBtn.disabled = !selectedStopped;
  }

  showBanner(message, type = 'info') {
    clearTimeout(this.bannerTimer);
    this.statusBanner.textContent = message;
    this.statusBanner.className = `status-banner banner-${type}`;
    this.statusBanner.hidden = false;
    this.bannerTimer = setTimeout(() => {
      this.statusBanner.hidden = true;
    }, type === 'error' ? 6000 : 3500);
  }

  async readErrorMessage(res) {
    try {
      const data = await res.json();
      if (data && data.error) return data.error;
    } catch (_) {
      // ignore non-JSON body
    }
    return `HTTP ${res.status}`;
  }

  openStartModal() {
    this.startRunForm.reset();
    this.activeRunWarning.hidden = !this.hasActiveRun();
    this.startRunModal.showModal();
    this.inputRunName.focus();
  }

  async handleStartRunSubmit(e) {
    e.preventDefault();

    let ambientTemp = null;
    const rawAmbient = this.inputAmbientTemp.value.trim();
    if (rawAmbient !== '') {
      const parsed = Number(rawAmbient);
      if (!Number.isFinite(parsed)) {
        this.showBanner('Ambient temperature must be a valid number.', 'error');
        return;
      }
      ambientTemp = parsed;
    }

    const payload = {
      name: this.inputRunName.value.trim(),
      flashlight: this.inputFlashlight.value.trim(),
      battery: this.inputBattery.value.trim(),
      mode_label: this.inputMode.value.trim(),
      ambient_temp_c: ambientTemp,
      notes: this.inputNotes.value.trim()
    };

    this.submitStartRunBtn.disabled = true;
    try {
      const res = await fetch(`${baseURL}/api/runs/start`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload)
      });
      if (!res.ok) {
        const msg = await this.readErrorMessage(res);
        this.showBanner(`Failed to start run: ${msg}`, 'error');
        return;
      }

      const created = await res.json();
      this.startRunModal.close();
      this.activeRunId = created.id;
      await this.loadRuns();
      this.showBanner(`Started Run #${created.id} — ${created.name}`, 'info');
    } catch (err) {
      console.error('Failed to start run:', err);
      this.showBanner('Network error while starting run.', 'error');
    } finally {
      this.submitStartRunBtn.disabled = false;
    }
  }

  async stopActiveRun() {
    if (!this.hasActiveRun()) return;

    this.stopRunBtn.disabled = true;
    try {
      const res = await fetch(`${baseURL}/api/runs/stop`, { method: 'POST' });
      if (!res.ok) {
        const msg = await this.readErrorMessage(res);
        this.showBanner(`Failed to stop run: ${msg}`, 'error');
        this.updateControlStates();
        return;
      }

      const data = await res.json();
      await this.loadRuns();
      const stopped = data.stopped_runs || 0;
      this.showBanner(stopped > 0 ? 'Stopped active run.' : 'No active run to stop.', 'info');
    } catch (err) {
      console.error('Failed to stop run:', err);
      this.showBanner('Network error while stopping run.', 'error');
      this.updateControlStates();
    }
  }

  async deleteSelectedRun() {
    if (!this.currentRun || this.currentRun.ended_at === null) return;

    const runId = this.currentRun.id;
    const runName = this.currentRun.name || 'Untitled';
    const confirmed = window.confirm(`Delete Run #${runId} ("${runName}") and all its readings?`);
    if (!confirmed) return;

    this.deleteRunBtn.disabled = true;
    try {
      const res = await fetch(`${baseURL}/api/runs/${runId}`, { method: 'DELETE' });
      if (!res.ok) {
        const msg = await this.readErrorMessage(res);
        this.showBanner(`Failed to delete run: ${msg}`, 'error');
        this.updateControlStates();
        return;
      }

      this.activeRunId = null;
      await this.loadRuns();
      this.showBanner(`Deleted Run #${runId}.`, 'info');
    } catch (err) {
      console.error('Failed to delete run:', err);
      this.showBanner('Network error while deleting run.', 'error');
      this.updateControlStates();
    }
  }

  async loadRuns() {
    try {
      const res = await fetch(`${baseURL}/api/runs`, { cache: 'no-store' });
      if (!res.ok) throw new Error(await this.readErrorMessage(res));
      const runs = await res.json();
      this.runs = Array.isArray(runs) ? runs : [];

      this.runSelect.innerHTML = '';
      if (this.runs.length === 0) {
        this.switchToken++;
        this.runSelect.innerHTML = '<option value="">No runs found</option>';
        this.activeRunId = null;
        this.currentRun = null;
        this.rawReadings = [];
        this.runTitle.textContent = 'Flashlight Telemetry Monitor';
        this.runDetails.textContent = 'No runs yet — click "+ New Run" to start';
        this.liveBadge.textContent = 'IDLE';
        this.liveBadge.className = 'status-badge badge-ended';
        this.chart.reset();
        this.clearStats();
        this.updateControlStates();
        return;
      }

      this.runs.forEach((r) => {
        const opt = document.createElement('option');
        opt.value = r.id;
        const status = r.ended_at === null ? '● LIVE' : 'ended';
        opt.textContent = `#${r.id} - ${r.name || 'Untitled'} (${status})`;
        this.runSelect.appendChild(opt);
      });

      const stillExists = this.runs.some((r) => String(r.id) === String(this.activeRunId));
      if (!this.activeRunId || !stillExists) {
        this.activeRunId = this.runs[0].id;
      }
      this.runSelect.value = this.activeRunId;
      await this.switchRun(this.activeRunId);
    } catch (err) {
      console.error('Failed to load runs:', err);
      this.showBanner(`Failed to load runs: ${err.message}`, 'error');
    }
  }

  async switchRun(runId) {
    const token = ++this.switchToken;
    this.activeRunId = runId;

    this.currentRun = null;
    this.rawReadings = [];
    this.lastTimestamp = 0;
    this.peakTemp = -Infinity;
    this.chart.resetZoom();

    await this.fetchRunData(false, token);
  }

  async fetchRunData(incremental = false, expectedToken = this.switchToken) {
    if (!this.activeRunId) return;

    try {
      const sinceQuery = incremental && this.lastTimestamp > 0 ? `?since=${this.lastTimestamp}` : '';
      const res = await fetch(`${baseURL}/api/runs/${this.activeRunId}/data${sinceQuery}`, { cache: 'no-store' });
      if (!res.ok || expectedToken !== this.switchToken) return;

      const { run, readings } = await res.json();
      if (expectedToken !== this.switchToken) return;

      this.currentRun = run;
      const runIdx = this.runs.findIndex((r) => r.id === run.id);
      if (runIdx !== -1) {
        this.runs[runIdx] = run;
      }
      this.renderHeader(run);
      this.updateControlStates();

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
    const details = [
      run.flashlight || 'Flashlight',
      run.battery || 'Battery',
      `Mode: ${run.mode_label || 'Default'}`
    ];
    if (isValidNum(run.ambient_temp_c)) {
      details.push(`Ambient: ${run.ambient_temp_c.toFixed(1)} °C`);
    }
    if (run.notes) {
      details.push(run.notes);
    }
    this.runDetails.textContent = details.join(' | ');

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