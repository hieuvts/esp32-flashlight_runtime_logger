class TelemetryChart {
  constructor(canvasId) {
    this.canvas = document.getElementById(canvasId);
    this.chart = null;
    this.init();
  }

  init() {
    const ctx = this.canvas.getContext('2d');
    this.chart = new Chart(ctx, {
      type: 'line',
      data: {
        labels: [],
        datasets: [
          {
            label: 'Voltage (V)',
            data: [],
            yAxisID: 'yVoltage',
            borderColor: '#4dabf7',
            backgroundColor: 'rgba(77, 171, 247, 0.08)',
            fill: false,
            tension: 0.15,
            borderWidth: 2,
            pointRadius: 0,
            pointHoverRadius: 4
          },
          {
            label: 'Current (mA)',
            data: [],
            yAxisID: 'yCurrent',
            borderColor: '#51cf66',
            backgroundColor: 'rgba(81, 207, 102, 0.08)',
            fill: false,
            tension: 0.15,
            borderWidth: 2,
            pointRadius: 0,
            pointHoverRadius: 4
          },
          {
            label: 'Temp (°C)',
            data: [],
            yAxisID: 'yTemp',
            borderColor: '#fd7e14',
            backgroundColor: 'rgba(253, 126, 20, 0.08)',
            fill: false,
            tension: 0.15,
            borderWidth: 2,
            pointRadius: 0,
            pointHoverRadius: 4
          },
          {
            label: 'Lux (lx)',
            data: [],
            yAxisID: 'yLux',
            borderColor: '#fcc419',
            backgroundColor: 'rgba(252, 196, 25, 0.08)',
            fill: false,
            tension: 0.15,
            borderWidth: 2,
            pointRadius: 0,
            pointHoverRadius: 4
          }
        ]
      },
      options: {
        responsive: true,
        maintainAspectRatio: false,
        animation: false,
        interaction: { intersect: false, mode: 'index' },
        scales: {
          x: {
            grid: { color: '#2e343d' },
            ticks: { color: '#8b949e', maxTicksLimit: 12 },
            title: { display: true, text: 'Elapsed Time (mm:ss)', color: '#8b949e' }
          },
          yVoltage: {
            type: 'linear',
            position: 'left',
            grid: { color: '#2e343d' },
            ticks: { color: '#4dabf7' },
            title: { display: true, text: 'Voltage (V)', color: '#4dabf7' }
          },
          yCurrent: {
            type: 'linear',
            position: 'right',
            grid: { drawOnChartArea: false },
            ticks: { color: '#51cf66' },
            title: { display: true, text: 'Current (mA)', color: '#51cf66' }
          },
          yTemp: {
            type: 'linear',
            position: 'right',
            grid: { drawOnChartArea: false },
            ticks: { color: '#fd7e14' },
            title: { display: true, text: 'Temp (°C)', color: '#fd7e14' }
          },
          yLux: {
            type: 'linear',
            position: 'right',
            grid: { drawOnChartArea: false },
            ticks: { color: '#fcc419' },
            title: { display: true, text: 'Lux (lx)', color: '#fcc419' }
          }
        },
        plugins: {
          legend: { labels: { color: '#e6edf3' } }
        }
      }
    });
  }

  update(labels, series) {
    this.chart.data.labels = labels;
    this.chart.data.datasets[0].data = series.voltage;
    this.chart.data.datasets[1].data = series.current;
    this.chart.data.datasets[2].data = series.temp;
    this.chart.data.datasets[3].data = series.lux;
    this.chart.update('none');
  }

  reset() {
    this.update([], { voltage: [], current: [], temp: [], lux: [] });
  }
}