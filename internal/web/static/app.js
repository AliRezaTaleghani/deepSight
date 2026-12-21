// deepSight dashboard: live stream, tables, chaos controls and demo traffic.
// set bar heights client-side to avoid template braces inside inline CSS
(function () {
  try {
    document.querySelectorAll('.bar').forEach(function (el) {
      var h = el.getAttribute('data-h');
      if (!h) return;
      el.style.height = h + 'px';
    });
  } catch (e) {
    // noop
  }
})();

// theme toggle
(function () {
  var btn = document.getElementById('btn-theme');
  function apply(theme) {
    if (theme) document.documentElement.setAttribute('data-theme', theme);
    else document.documentElement.removeAttribute('data-theme');
  }
  btn.addEventListener('click', function () {
    var cur = document.documentElement.getAttribute('data-theme');
    var next = cur === 'light' ? 'dark' : 'light';
    apply(next);
    try { localStorage.setItem('deepsight.theme', next); } catch (e) { }
  });
})();

// Trace IDs: a short, copyable id. Search it in HVO (Traces) to see the
// whole request: browser, this server, the cache and any upstream call.
function deepsightTraceCell(id) {
  var td = document.createElement('td'); td.className = 'mono small';
  if (!id) return td;
  var b = document.createElement('button');
  b.type = 'button'; b.className = 'linkbtn mono trace-id';
  b.setAttribute('data-trace', id); b.title = id + ' (click to copy)';
  b.textContent = id.slice(0, 8);
  td.appendChild(b);
  return td;
}
window.deepsightTraceCell = deepsightTraceCell;

document.addEventListener('click', function (ev) {
  var el = ev.target.closest && ev.target.closest('[data-trace]');
  if (!el) return;
  var id = el.getAttribute('data-trace'), old = el.textContent;
  var done = function () { el.textContent = 'copied'; setTimeout(function () { el.textContent = old; }, 1200); };
  if (navigator.clipboard && navigator.clipboard.writeText) navigator.clipboard.writeText(id).then(done, done); else done();
});

// copy endpoint paths
(function () {
  document.querySelectorAll('[data-copy]').forEach(function (el) {
    el.addEventListener('click', function () {
      var text = location.origin + el.getAttribute('data-copy');
      var done = function () {
        var old = el.textContent;
        el.textContent = 'copied';
        setTimeout(function () { el.textContent = old; }, 1200);
      };
      if (navigator.clipboard && navigator.clipboard.writeText) {
        navigator.clipboard.writeText(text).then(done, done);
      } else {
        done();
      }
    });
  });
})();

// shared row renderer for the recent-requests table
function renderRecent(rows) {
  var body = document.querySelector('#recent-table tbody');
  if (!body) return;
  body.textContent = '';
  if (!rows || !rows.length) {
    var tr = document.createElement('tr');
    var td = document.createElement('td');
    td.colSpan = 7; td.className = 'muted'; td.textContent = 'no requests recorded yet';
    tr.appendChild(td); body.appendChild(tr);
    return;
  }
  rows.forEach(function (r) {
    var tr = document.createElement('tr');

    var t = document.createElement('td'); t.className = 'mono';
    t.textContent = new Date(r.time).toLocaleTimeString();
    tr.appendChild(t);

    var m = document.createElement('td'); m.textContent = r.method; tr.appendChild(m);

    var route = document.createElement('td'); route.className = 'mono'; route.textContent = r.route; tr.appendChild(route);

    var st = document.createElement('td');
    var badge = document.createElement('span');
    badge.className = 'status ' + (r.status >= 500 ? 'status-bad' : (r.status >= 400 ? 'status-warn' : 'status-ok'));
    badge.textContent = r.status;
    st.appendChild(badge); tr.appendChild(st);

    var d = document.createElement('td'); d.textContent = r.duration_ms; tr.appendChild(d);

    var c = document.createElement('td'); c.className = 'mono small'; c.textContent = r.client_ip || ''; tr.appendChild(c);

    tr.appendChild(window.deepsightTraceCell(r.trace_id));

    body.appendChild(tr);
  });
}

function renderSLO(s) {
  if (!s) return;
  var er = document.getElementById('error-rate');
  if (er) er.textContent = (s.error_rate * 100).toFixed(1) + '%';
  var det = document.getElementById('slo-detail');
  if (det) det.textContent = s.count + ' measured • avg ' + s.avg_ms.toFixed(1) + 'ms • max ' + s.max_ms + 'ms • ' + s.requests_per_min + ' req/min';
}

// live latency heatmap: 60 one-second columns × latency bands
(function () {
  var canvas = document.getElementById('heatmap');
  if (!canvas) return;
  var ctx = canvas.getContext('2d');
  if (!ctx) return;
  var current = null;

  // thermal scale that stays readable on both the dark and light theme
  function heatColor(t) {
    var hue = 220 - 220 * t;
    var light = 42 + 18 * t;
    return 'hsl(' + hue.toFixed(0) + ' 85% ' + light.toFixed(0) + '%)';
  }

  function draw() {
    if (!current) return;
    var W = canvas.width, H = canvas.height;
    var padL = 62, padR = 10, padT = 12, padB = 26;
    var gridW = W - padL - padR;
    var gridH = H - padT - padB;
    var rows = current.rows || (current.values || []).length || 0;
    var cols = current.columns || 0;
    if (!rows || !cols) return;
    var cw = gridW / cols;
    var ch = gridH / rows;

    ctx.clearRect(0, 0, W, H);
    ctx.fillStyle = 'rgba(127,127,127,0.05)';
    ctx.fillRect(padL, padT, gridW, gridH);

    var max = Math.max(1, current.max || 0);
    var denom = Math.log1p(max);
    for (var r = 0; r < rows; r++) {
      var row = current.values[r] || [];
      var y = padT + (rows - 1 - r) * ch;
      for (var c = 0; c < cols; c++) {
        var v = row[c] || 0;
        if (v <= 0) continue;
        var t = denom > 0 ? Math.log1p(v) / denom : 0;
        ctx.fillStyle = heatColor(Math.max(0.08, Math.min(1, t)));
        ctx.fillRect(padL + c * cw + 0.5, y + 0.5, Math.max(1, cw - 1), Math.max(1, ch - 1));
      }
    }

    ctx.strokeStyle = 'rgba(127,127,127,0.14)';
    ctx.lineWidth = 1;
    for (var gy = 0; gy <= rows; gy++) {
      var yLine = Math.round(padT + gy * ch) + 0.5;
      ctx.beginPath(); ctx.moveTo(padL, yLine); ctx.lineTo(padL + gridW, yLine); ctx.stroke();
    }
    for (var gx = 0; gx <= cols; gx += 10) {
      var xLine = Math.round(padL + gx * cw) + 0.5;
      ctx.beginPath(); ctx.moveTo(xLine, padT); ctx.lineTo(xLine, padT + gridH); ctx.stroke();
    }

    var styles = getComputedStyle(document.documentElement);
    var muted = (styles.getPropertyValue('--muted') || '#9fb0c8').trim();
    ctx.fillStyle = muted;
    ctx.font = '11px ui-monospace, SFMono-Regular, Menlo, Consolas, monospace';
    ctx.textBaseline = 'middle';
    ctx.textAlign = 'right';
    var bands = current.bands || [];
    for (var br = 0; br < rows; br++) {
      var label = bands[br] || '';
      var labelY = padT + (rows - 1 - br) * ch + ch / 2;
      ctx.fillText(label, padL - 8, labelY);
    }
    ctx.textAlign = 'center';
    ctx.textBaseline = 'top';
    [[0, '-60s'], [Math.floor(cols / 2), '-30s'], [cols - 1, 'now']].forEach(function (m) {
      ctx.fillText(m[1], padL + (m[0] + 0.5) * cw, padT + gridH + 7);
    });

    var peak = document.getElementById('heatmap-peak');
    if (peak) peak.textContent = 'peak ' + (current.max || 0) + ' req/s/band';
  }

  function apply(data) {
    if (!data || !data.values) return;
    current = data;
    draw();
  }

  window.__renderHeatmap = apply;

  fetch('/api/heatmap', { cache: 'no-store' }).then(function (res) {
    if (!res.ok) throw new Error('http ' + res.status);
    return res.json();
  }).then(apply).catch(function () { /* SSE keeps trying */ });
})();

// poll recent requests (the dashboard already rendered the first 20)
(function () {
  async function poll() {
    try {
      const res = await fetch('/api/recent?limit=20', { cache: 'no-store' });
      if (!res.ok) return;
      const data = await res.json();
      renderRecent(data.requests);
      renderSLO(data.slo);
    } catch (e) { /* noop */ }
  }
  poll();
  setInterval(poll, 3000);
})();

// dependency checks
(function () {
  function renderChecks(checks) {
    var list = document.getElementById('checks-list');
    if (!list) return;
    list.textContent = '';
    if (!checks || !checks.length) {
      var li = document.createElement('li');
      li.className = 'muted small';
      li.textContent = 'no checks configured';
      list.appendChild(li);
      return;
    }
    checks.forEach(function (c) {
      var li = document.createElement('li');
      li.className = 'check ' + (c.up ? 'check-ok' : 'check-bad');

      var dot = document.createElement('span'); dot.className = 'dot'; li.appendChild(dot);

      var name = document.createElement('span'); name.className = 'check-name'; name.textContent = c.name; li.appendChild(name);

      var lat = document.createElement('span'); lat.className = 'muted small'; lat.textContent = (c.latency_ms || 0) + 'ms'; li.appendChild(lat);

      var detail = document.createElement('span'); detail.className = 'muted small mono';
      detail.textContent = c.error ? c.error : (c.status ? 'HTTP ' + c.status : 'ok');
      li.appendChild(detail);

      list.appendChild(li);
    });
  }
  async function poll() {
    try {
      const res = await fetch('/api/checks', { cache: 'no-store' });
      if (!res.ok) return;
      const data = await res.json();
      renderChecks(data.checks);
    } catch (e) { /* noop */ }
  }
  poll();
  setInterval(poll, 10000);
})();

// chaos controls (per-browser cookie)
(function () {
  var form = document.getElementById('chaos-form');
  if (!form) return;
  var badge = document.getElementById('chaos-badge');

  function show(data) {
    var cfg = (data && data.chaos) || {};
    var paused = !!(data && data.paused);
    var on = cfg.error > 0 || cfg.latency_ms > 0;
    if (badge) {
      badge.textContent = paused ? 'paused' : (on ? 'on' : 'off');
      badge.className = 'badge ' + (paused || on ? 'badge-warn' : 'badge-off');
    }
    var note = document.getElementById('chaos-paused');
    if (note) {
      if (paused) {
        var secs = (data && data.resume_in_seconds) || 0;
        note.textContent = 'Faults are paused for ' + secs + 's while HVO verifies this release; they resume automatically.';
        note.style.display = '';
      } else {
        note.style.display = 'none';
      }
    }
    if (!data || !data.chaos) return;
    document.getElementById('chaos-error').value = cfg.error || 0;
    document.getElementById('chaos-latency').value = cfg.latency_ms || 0;
    document.getElementById('chaos-jitter').value = cfg.jitter_ms || 0;
  }

  async function load() {
    try {
      const res = await fetch('/chaos', { cache: 'no-store' });
      if (!res.ok) return;
      const data = await res.json();
      show(data);
    } catch (e) { /* noop */ }
  }

  form.addEventListener('submit', async function (ev) {
    ev.preventDefault();
    var body = new URLSearchParams({
      error: document.getElementById('chaos-error').value || '0',
      latency: document.getElementById('chaos-latency').value || '0',
      jitter: document.getElementById('chaos-jitter').value || '0'
    });
    try {
      const res = await fetch('/chaos', { method: 'POST', body: body });
      const data = await res.json();
      show(data);
    } catch (e) { /* noop */ }
  });

  var off = document.getElementById('chaos-off');
  off.addEventListener('click', async function () {
    try {
      const res = await fetch('/chaos?off=1', { method: 'POST' });
      const data = await res.json();
      show(data);
    } catch (e) { /* noop */ }
  });

  var tryBtn = document.getElementById('chaos-try');
  if (tryBtn) tryBtn.addEventListener('click', async function () {
    var out = document.getElementById('chaos-result');
    var t0 = performance.now();
    try {
      const res = await fetch('/demo?fail=1', { cache: 'no-store' });
      var note = res.headers.get('X-Chaos') ? '' : ' (no fault applied; paused or error rate 0)';
      out.textContent = 'GET /demo?fail=1 -> ' + res.status + ' in ' + Math.round(performance.now() - t0) + 'ms' + note;
    } catch (e) {
      out.textContent = 'GET /demo?fail=1 failed: ' + String(e);
    }
  });

  load();
})();

// connect to SSE for live updates with reconnect
(function () {
  var es = null;
  var retries = 0;
  function connect() {
    if (es) try { es.close(); } catch (e) { }
    es = new EventSource('/events');
    es.onmessage = function (ev) {
      retries = 0;
      try {
        const d = JSON.parse(ev.data);
        // numeric updates
        var elReqTotal = document.getElementById('requestsTotal'); if (elReqTotal) elReqTotal.textContent = d.requests_total;
        var elReqPerMin = document.getElementById('requestsPerMin'); if (elReqPerMin) elReqPerMin.textContent = 'Last 60s: ' + d.requests_per_min;
        var elMem = document.getElementById('memAlloc'); if (elMem) elMem.textContent = d.mem_alloc_mb.toFixed(2) + ' MiB';
        var elGr = document.getElementById('goroutines'); if (elGr) elGr.textContent = d.goroutines;
        var elUp = document.getElementById('uptime'); if (elUp) elUp.textContent = d.uptime;
        renderSLO(d.slo);
        if (d.latency_heatmap && window.__renderHeatmap) window.__renderHeatmap(d.latency_heatmap);
        // update sparkline bars smoothly using raw counts (FIFO ordered)
        var counts = d.counts || [];
        // keep last counts available for tooltip comparisons
        try { window.__lastCounts = counts.slice(); } catch (e) { window.__lastCounts = counts; }
        var sp = document.getElementById('sparkline');
        var bars = document.querySelectorAll('#sparkline .bar');
        // compute scale using max of counts and 1
        var max = 1;
        for (var i = 0; i < counts.length; i++) if (counts[i] > max) max = counts[i];
        var chartH = 120;
        if (counts.length && bars.length === counts.length) {
          for (var i = 0; i < bars.length; i++) {
            var h = Math.max(2, Math.round((counts[i] / max) * chartH));
            bars[i].setAttribute('data-h', h);
            bars[i].style.height = h + 'px';
            bars[i].setAttribute('title', counts[i]);
          }
        } else if (counts.length) {
          // rebuild bars from counts
          sp.textContent = '';
          counts.forEach(function (c) {
            var h = Math.max(2, Math.round((c / max) * chartH));
            var b = document.createElement('div');
            b.className = 'bar';
            b.style.height = h + 'px';
            b.setAttribute('data-h', h);
            b.setAttribute('title', c);
            sp.appendChild(b);
          });
        }
        var scaleEl = document.getElementById('chart-scale');
        if (scaleEl) scaleEl.textContent = 'peak ' + max + '/s';
      } catch (e) { /* noop */ }
    };
    es.onerror = function () {
      // try to reconnect with exponential backoff
      try { es.close(); } catch (e) { }
      es = null;
      retries++;
      var backoff = Math.min(30, Math.pow(2, Math.min(retries, 6))); // seconds
      setTimeout(connect, backoff * 1000);
    };
  }
  // initial connect
  connect();
})();

// Demo traffic: a steady stream of requests to /demo from this browser, so
// the chaos settings above show up in the heatmap, the error rate and HVO.
(function () {
  var start = document.getElementById('traffic-start');
  if (!start) return;
  var stop = document.getElementById('traffic-stop');
  var status = document.getElementById('traffic-status');
  var timer = null, sent = 0, failed = 0, left = 0;
  function done(text) {
    clearInterval(timer); timer = null;
    start.disabled = false; stop.disabled = true;
    status.textContent = text + ': ' + sent + ' sent, ' + failed + ' failed';
  }
  start.addEventListener('click', function () {
    var rps = Math.min(50, Math.max(1, parseInt(document.getElementById('traffic-rps').value, 10) || 5));
    left = Math.min(300, Math.max(1, parseInt(document.getElementById('traffic-seconds').value, 10) || 30));
    sent = 0; failed = 0;
    start.disabled = true; stop.disabled = false;
    timer = setInterval(function () {
      for (var i = 0; i < rps; i++) {
        fetch('/demo?fail=1', { cache: 'no-store' })
          .then(function (r) { sent++; if (!r.ok) failed++; })
          .catch(function () { sent++; failed++; });
      }
      left--;
      status.textContent = 'running, ' + left + 's left: ' + sent + ' sent, ' + failed + ' failed';
      if (left <= 0) done('done');
    }, 1000);
  });
  stop.addEventListener('click', function () { done('stopped'); });
})();
