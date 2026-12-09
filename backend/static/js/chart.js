function formatElapsedTime(totalSec) {
  const safe = Math.max(0, Math.round(totalSec));
  const h = Math.floor(safe / 3600);
  const m = Math.floor((safe % 3600) / 60);
  const s = safe % 60;
  if (h > 0) {
    return `${String(h).padStart(2, '0')}:${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`;
  }
  return `${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`;
}

// Prevents 1-LSB sensor quantization noise from stretching across the full chart height
function enforceMinSpan(minSpan, floorZero = false) {
  return (scale) => {
    if (!Number.isFinite(scale.min) || !Number.isFinite(scale.max)) return;
    const span = scale.max - scale.min;
    if (span < minSpan) {
      const mid = (scale.min + scale.max) / 2;
      scale.min = mid - minSpan / 2;
      scale.max = mid + minSpan / 2;
    }
    if (floorZero && scale.min < 0) {
      scale.min = 0;
      if (scale.max < minSpan) {
        scale.max = minSpan;
      }
    }
  };
}

class TelemetryChart {
  constructor(canvasId, { onZoomStateChange } = {}) {
    this.canvas = document.getElementById(canvasId);
    this.onZoomStateChange = onZoomStateChange || (() => {});
    this.chart = null;
    this.init();
  }

  init() {
    const ctx = this.canvas.getContext('2d');
    const defaultLegendClick = Chart.defaults.plugins.legend.onClick;

    this.chart = new Chart(ctx, {
      type: 'line',
      data: {
        datasets: [
          {
            label: 'Voltage (V)',
            data: [],
            yAxisID: 'yVoltage',
            borderColor: '#4dabf7',
            backgroundColor: 'rgba(77, 171, 247, 0.08)',
            fill: false,
            tension: 0,
            cubicInterpolationMode: 'monotone',
            borderWidth: 2,
            pointRadius: 0,
            pointHoverRadius: 4,
            spanGaps: true
          },
          {
            label: 'Current (mA)',
            data: [],
            yAxisID: 'yCurrent',
            borderColor: '#51cf66',
            backgroundColor: 'rgba(81, 207, 102, 0.08)',
            fill: false,
            tension: 0,
            cubicInterpolationMode: 'monotone',
            borderWidth: 2,
            pointRadius: 0,
            pointHoverRadius: 4,
            spanGaps: true
          },
          {
            label: 'Temp (°C)',
            data: [],
            yAxisID: 'yTemp',
            borderColor: '#fd7e14',
            backgroundColor: 'rgba(253, 126, 20, 0.08)',
            fill: false,
            tension: 0,
            cubicInterpolationMode: 'monotone',
            borderWidth: 2,
            pointRadius: 0,
            pointHoverRadius: 4,
            spanGaps: true
          },
          {
            label: 'Lux (lx)',
            data: [],
            yAxisID: 'yLux',
            borderColor: '#fcc419',
            backgroundColor: 'rgba(252, 196, 25, 0.08)',
            fill: false,
            tension: 0,
            cubicInterpolationMode: 'monotone',
            borderWidth: 2,
            pointRadius: 0,
            pointHoverRadius: 4,
            spanGaps: true
          }
        ]
      },
      options: {
        responsive: true,
        maintainAspectRatio: false,
        animation: false,
        parsing: false,
        normalized: true,
        interaction: { intersect: false, mode: 'index', axis: 'x' },
        scales: {
          x: {
            type: 'linear',
            grid: { color: '#2e343d' },
            ticks: {
              color: '#8b949e',
              maxTicksLimit: 12,
              callback: (val) => formatElapsedTime(val)
            },
            title: { display: true, text: 'Elapsed Time', color: '#8b949e' }
          },
          yVoltage: {
            type: 'linear',
            position: 'left',
            grid: { color: '#2e343d' },
            ticks: { color: '#4dabf7' },
            title: { display: true, text: 'Voltage (V)', color: '#4dabf7' },
            afterDataLimits: enforceMinSpan(0.05, false)
          },
          yCurrent: {
            type: 'linear',
            position: 'right',
            grid: { drawOnChartArea: false },
            ticks: { color: '#51cf66' },
            title: { display: true, text: 'Current (mA)', color: '#51cf66' },
            afterDataLimits: enforceMinSpan(10, true)
          },
          yTemp: {
            type: 'linear',
            position: 'right',
            grid: { drawOnChartArea: false },
            ticks: { color: '#fd7e14' },
            title: { display: true, text: 'Temp (°C)', color: '#fd7e14' },
            afterDataLimits: enforceMinSpan(2, false)
          },
          yLux: {
            type: 'linear',
            position: 'right',
            grid: { drawOnChartArea: false },
            ticks: { color: '#fcc419' },
            title: { display: true, text: 'Lux (lx)', color: '#fcc419' },
            afterDataLimits: enforceMinSpan(5, true)
          }
        },
        plugins: {
          legend: {
            labels: { color: '#e6edf3' },
            onClick: (e, legendItem, legend) => {
              defaultLegendClick.call(legend, e, legendItem, legend);
              const ci = legend.chart;
              const ds = ci.data.datasets[legendItem.datasetIndex];
              if (ds && ds.yAxisID && ci.options.scales[ds.yAxisID]) {
                ci.options.scales[ds.yAxisID].display = ci.isDatasetVisible(legendItem.datasetIndex);
                ci.update('none');
              }
            }
          },
          tooltip: {
            backgroundColor: 'rgba(18, 20, 23, 0.94)',
            borderColor: '#2e343d',
            borderWidth: 1,
            titleColor: '#ffffff',
            bodyColor: '#e6edf3',
            callbacks: {
              title: (items) => {
                if (!items.length) return '';
                return `Elapsed: ${formatElapsedTime(items[0].parsed.x)}`;
              },
              label: (ctx) => {
                const y = ctx.parsed.y;
                if (y === null || y === undefined || !Number.isFinite(y)) {
                  return `${ctx.dataset.label}: --`;
                }
                const idx = ctx.datasetIndex;
                const decimals = idx === 0 ? 3 : idx === 1 ? 2 : 1;
                return `${ctx.dataset.label}: ${y.toFixed(decimals)}`;
              }
            }
          },
          zoom: {
            limits: {
              x: { min: 0, max: 60, minRange: 5 }
            },
            pan: {
              enabled: true,
              mode: 'x',
              onPanComplete: () => this.notifyZoomState()
            },
            zoom: {
              wheel: { enabled: true },
              pinch: { enabled: true },
              mode: 'x',
              onZoomComplete: () => this.notifyZoomState()
            }
          }
        }
      }
    });

    // Double-click anywhere on the chart to reset zoom
    this.canvas.addEventListener('dblclick', () => this.resetZoom());
  }

  isZoomed() {
    return typeof this.chart.isZoomedOrPanned === 'function'
      ? this.chart.isZoomedOrPanned()
      : false;
  }

  notifyZoomState() {
    this.onZoomStateChange(this.isZoomed());
  }

  resetZoom() {
    if (typeof this.chart.resetZoom === 'function') {
      this.chart.resetZoom('none');
    }
    this.notifyZoomState();
  }

  update(series, { smoothEnabled = false, maxElapsedSec = 60 } = {}) {
    const tension = smoothEnabled ? 0.25 : 0;

    this.chart.data.datasets[0].data = series.voltage;
    this.chart.data.datasets[1].data = series.current;
    this.chart.data.datasets[2].data = series.temp;
    this.chart.data.datasets[3].data = series.lux;

    this.chart.data.datasets.forEach((ds) => {
      ds.tension = tension;
      // Show visible dots when a run only has 1-2 readings; hide for dense curves
      ds.pointRadius = ds.data.length <= 2 ? 3 : 0;
    });

    // Keep zoom/pan upper bound in sync as live runs grow
    this.chart.options.plugins.zoom.limits.x.min = 0;
    this.chart.options.plugins.zoom.limits.x.max = Math.max(10, maxElapsedSec);

    this.chart.update('none');
  }

  reset() {
    this.chart.data.datasets.forEach((ds) => {
      ds.data = [];
    });
    this.chart.options.plugins.zoom.limits.x.min = 0;
    this.chart.options.plugins.zoom.limits.x.max = 60;
    this.resetZoom();
    this.chart.update('none');
  }
}