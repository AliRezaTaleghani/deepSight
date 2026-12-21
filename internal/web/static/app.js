// deepSight dashboard: live stream, tables, chaos controls, load tester.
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

// small helper to fetch and show JSON/text
async function fetchText(path, targetEl) {
  try {
    const res = await fetch(path);
    const txt = await res.text();
    document.getElementById(targetEl).textContent = txt;
  } catch (e) {
    document.getElementById(targetEl).textContent = String(e);
  }
}

document.getElementById('btn-version').addEventListener('click', function () { fetchText('/version', 'out-version'); });
document.getElementById('btn-ready').addEventListener('click', function () { fetchText('/ready', 'out-ready'); });
document.getElementById('btn-toggle-ready').addEventListener('click', async function () {
  try {
    // flip readiness
    const res = await fetch('/toggle-ready');
    const txt = await res.text();
    try {
      document.getElementById('out-ready').textContent = JSON.stringify(JSON.parse(txt), null, 2);
    } catch (e) {
      document.getElementById('out-ready').textContent = txt;
    }
  } catch (e) { document.getElementById('out-ready').textContent = String(e); }
});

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
      detail.textContent = c.error ? c.error : ('HTTP ' + c.status);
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
        // if there's an active planned schedule, include its peak so overlay is visible
        if (window.__plannedSchedule && window.__plannedSchedule.length) {
          var peak = Math.max.apply(null, window.__plannedSchedule.concat([0]));
          if (peak > max) max = peak;
        }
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
        // render overlay of planned schedule if present
        if (window.__plannedSchedule && window.__plannedSchedule.length) {
          // draw overlay heights onto small semi-transparent bars atop sparkline
          var overlay = document.querySelectorAll('#sparkline .overlay');
          if (overlay.length !== counts.length) {
            // rebuild overlays
            document.querySelectorAll('#sparkline .overlay').forEach(function (el) { el.remove(); });
            // create overlay divs
            counts.forEach(function () {
              var ov = document.createElement('div');
              ov.className = 'overlay';
              ov.style.bottom = '8px';
              ov.style.transition = 'height 300ms ease';
              ov.style.pointerEvents = 'auto';
              sp.appendChild(ov);
            });
            // ensure sparkline is positioned
            sp.style.position = sp.style.position || 'relative';
          }
          // compute overlay mapping: align planned schedule to the right of counts
          var ovEls = document.querySelectorAll('#sparkline .overlay');
          var barsNow = document.querySelectorAll('#sparkline .bar');
          var sched = window.__plannedSchedule;
          var start = Math.max(0, counts.length - sched.length);
          for (var i = 0; i < counts.length; i++) {
            var val = 0;
            var idx = i - start;
            if (idx >= 0 && idx < sched.length) val = sched[idx];
            var oh = Math.max(0, Math.round((val / max) * chartH));
            if (ovEls[i]) {
              // align overlay horizontally with its corresponding bar if possible
              var left = 0, w = 8;
              if (barsNow[i]) {
                left = barsNow[i].offsetLeft + 'px';
                w = barsNow[i].offsetWidth + 'px';
              } else {
                // approximate based on index
                left = (i * 10) + 'px';
              }
              ovEls[i].style.left = left;
              ovEls[i].style.width = w;
              ovEls[i].style.height = oh + 'px';
              ovEls[i].setAttribute('data-planned', String(val));
              ovEls[i].setAttribute('data-index', String(i));
              ovEls[i].setAttribute('title', 'planned: ' + String(val));
            }
          }
        }
        // update client info if present in payload
        if (d.client_ip) { var ci = document.getElementById('clientInfo'); if (ci) ci.textContent = d.client_ip + ' • ' + (d.client_method || '') + ' ' + (d.client_path || ''); }
        if (d.client_ua) { var cua = document.getElementById('clientUA'); if (cua) cua.textContent = 'UA: ' + d.client_ua; }
        if (d.client_headers) {
          var ul = document.getElementById('clientHeadersList');
          if (ul) {
            ul.textContent = '';
            Object.keys(d.client_headers).forEach(function (k) {
              var li = document.createElement('li');
              var strong = document.createElement('strong');
              strong.textContent = k + ':';
              li.appendChild(strong);
              li.appendChild(document.createTextNode(' ' + d.client_headers[k]));
              ul.appendChild(li);
            });
          }
        }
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

// client-side load tester (supports fixed and ramp modes)
var loadInterval = null;
var loadRequests = 0;
document.getElementById('btn-start-load').addEventListener('click', function () {
  var rps = parseInt(document.getElementById('load-rps').value || '10', 10);
  var dur = parseInt(document.getElementById('load-dur').value || '10', 10);
  var mode = document.getElementById('load-mode').value || 'fixed';
  if (rps <= 0 || dur <= 0) return;
  var btnStart = document.getElementById('btn-start-load');
  document.getElementById('btn-start-load').disabled = true;
  // show running state
  try { btnStart.classList.add('btn-running'); btnStart.textContent = 'Running…'; } catch (e) { }
  document.getElementById('btn-stop-load').disabled = false;
  document.getElementById('load-status').textContent = 'running';
  loadRequests = 0;
  var elapsed = 0;
  // compute per-second schedule depending on mode
  var schedule = [];
  if (mode === 'fixed') {
    for (var t = 0; t < dur; t++) schedule.push(rps);
  } else {
    // ramp mode: use configurable phase percentages (up/hold/down)
    var curve = document.getElementById('curve-type') ? document.getElementById('curve-type').value : 'sigmoid';
    function applyCurve(f) {
      if (curve === 'linear') return f;
      if (curve === 'expo') return (Math.exp(f) - 1) / (Math.E - 1);
      return f * f * (3 - 2 * f);
    }
    // read and normalize phase inputs
    var up = parseFloat(document.getElementById('phase-up').value || '70');
    var hold = parseFloat(document.getElementById('phase-hold').value || '20');
    var down = parseFloat(document.getElementById('phase-down').value || '10');
    var total = up + hold + down;
    if (!isFinite(total) || total <= 0) { up = 70; hold = 20; down = 10; total = 100; }
    var rampUpPct = up / total, holdPct = hold / total, rampDownPct = down / total;
    var rampUpSec = Math.max(1, Math.floor(dur * rampUpPct));
    var holdSec = Math.max(0, Math.floor(dur * holdPct));
    var rampDownSec = Math.max(0, dur - rampUpSec - holdSec);
    // ramp up
    for (var i = 0; i < rampUpSec; i++) {
      var frac = (rampUpSec === 1) ? 1 : (i + 1) / rampUpSec;
      var adj = applyCurve(frac);
      var v = Math.max(1, Math.round(1 + adj * (rps - 1)));
      schedule.push(v);
    }
    // hold
    for (var i = 0; i < holdSec; i++) schedule.push(rps);
    // ramp down
    for (var i = 0; i < rampDownSec; i++) {
      var frac = (rampDownSec === 1) ? 1 : (i + 1) / rampDownSec;
      var adj = applyCurve(1 - frac);
      var v = Math.max(0, Math.round(rps * adj));
      schedule.push(v);
    }
    // normalize schedule length
    while (schedule.length < dur) schedule.push(0);
    if (schedule.length > dur) schedule = schedule.slice(0, dur);
  }

  // expose planned schedule for overlay and draw preview
  window.__plannedSchedule = schedule.slice();
  drawCurve(window.__plannedSchedule);
  // schedule per-second bursts based on schedule array
  var idx = 0;
  loadInterval = setInterval(function () {
    var curRps = schedule[idx] || 0;
    for (var i = 0; i < curRps; i++) {
      fetch('/demo?fail=1').then(() => { loadRequests++; }).catch(() => { });
    }
    elapsed++;
    idx++;
    document.getElementById('load-status').textContent = 'sent: ' + loadRequests + ' elapsed: ' + elapsed + 's';
    if (elapsed >= dur) {
      clearInterval(loadInterval); loadInterval = null;
      var btnStart = document.getElementById('btn-start-load');
      document.getElementById('btn-start-load').disabled = false;
      try { btnStart.classList.remove('btn-running'); btnStart.textContent = 'Start load'; } catch (e) { }
      document.getElementById('btn-stop-load').disabled = true;
      document.getElementById('load-status').textContent = 'done, sent: ' + loadRequests;
    }
  }, 1000);
});
document.getElementById('btn-stop-load').addEventListener('click', function () {
  if (loadInterval) clearInterval(loadInterval);
  loadInterval = null;
  var btnStart = document.getElementById('btn-start-load');
  document.getElementById('btn-start-load').disabled = false;
  try { btnStart.classList.remove('btn-running'); btnStart.textContent = 'Start load'; } catch (e) { }
  document.getElementById('btn-stop-load').disabled = true;
  document.getElementById('load-status').textContent = 'stopped';
  // clear planned curve
  window.__plannedSchedule = [];
  drawCurve([]);
});

// initial warm fetch for version and readiness
fetchText('/version', 'out-version');
fetchText('/ready', 'out-ready');

// overlay tooltip for planned schedule bars (delegated)
(function () {
  var tip = document.getElementById('overlay-tooltip');
  var sp = document.getElementById('sparkline');
  if (!tip || !sp) return;
  sp.addEventListener('mousemove', function (ev) {
    try {
      var target = ev.target;
      var ov = (target && target.closest) ? target.closest('.overlay') : null;
      if (!ov) { tip.classList.remove('visible'); tip.setAttribute('aria-hidden', 'true'); return; }
      var planned = ov.getAttribute('data-planned') || '0';
      var idx = ov.getAttribute('data-index') || '';
      tip.textContent = '';
      var strong = document.createElement('strong');
      strong.textContent = planned + ' rps';
      tip.appendChild(strong);
      tip.appendChild(document.createElement('br'));
      var span = document.createElement('span');
      span.style.fontSize = '11px';
      span.style.color = 'var(--muted)';
      span.textContent = 'sec: ' + idx;
      tip.appendChild(span);
      tip.style.left = (ev.clientX) + 'px';
      tip.style.top = (ev.clientY - 12) + 'px';
      tip.classList.add('visible'); tip.setAttribute('aria-hidden', 'false');
    } catch (e) { /* noop */ }
  });
  sp.addEventListener('mouseleave', function () { tip.classList.remove('visible'); tip.setAttribute('aria-hidden', 'true'); });
})();

// persist/load load-tester settings to localStorage
(function () {
  var key = 'deepsight.loadertester.v1';
  function save() {
    try {
      var payload = {
        rps: document.getElementById('load-rps').value,
        dur: document.getElementById('load-dur').value,
        mode: document.getElementById('load-mode').value,
        curve: document.getElementById('curve-type').value,
        up: document.getElementById('phase-up').value,
        hold: document.getElementById('phase-hold').value,
        down: document.getElementById('phase-down').value
      };
      localStorage.setItem(key, JSON.stringify(payload));
    } catch (e) { /* noop */ }
  }
  function load() {
    try {
      var raw = localStorage.getItem(key);
      if (!raw) return;
      var p = JSON.parse(raw);
      if (!p) return;
      if (p.rps) document.getElementById('load-rps').value = p.rps;
      if (p.dur) document.getElementById('load-dur').value = p.dur;
      if (p.mode) document.getElementById('load-mode').value = p.mode;
      if (p.curve) document.getElementById('curve-type').value = p.curve;
      if (p.up) { document.getElementById('phase-up').value = p.up; document.getElementById('phase-up-range').value = p.up; }
      if (p.hold) { document.getElementById('phase-hold').value = p.hold; document.getElementById('phase-hold-range').value = p.hold; }
      if (p.down) { document.getElementById('phase-down').value = p.down; document.getElementById('phase-down-range').value = p.down; }
    } catch (e) { /* noop */ }
  }
  // sync sliders/inputs and summary
  function updatePhaseSummary() {
    var up = parseFloat(document.getElementById('phase-up').value || '70');
    var hold = parseFloat(document.getElementById('phase-hold').value || '20');
    var down = parseFloat(document.getElementById('phase-down').value || '10');
    var total = up + hold + down; if (!isFinite(total) || total <= 0) total = 100;
    var nu = (up / total) || 0; var nh = (hold / total) || 0; var nd = (down / total) || 0;
    document.getElementById('phase-summary').textContent = 'Normalized: Up ' + nu.toFixed(2) + ' • Hold ' + nh.toFixed(2) + ' • Down ' + nd.toFixed(2);
  }
  // linked sliders: when one changes, adjust the other two proportionally to keep total ~= 100
  function adjustLinked(changedNumId, newVal) {
    var ids = ['phase-up', 'phase-hold', 'phase-down'];
    // clamp
    newVal = Math.max(0, Math.min(100, Number(newVal) || 0));
    // read current values
    var vals = {};
    ids.forEach(function (id) { vals[id] = Number(document.getElementById(id).value) || 0; });
    vals[changedNumId] = newVal;
    var remaining = 100 - vals[changedNumId];
    if (remaining <= 0) {
      // set others to zero
      ids.forEach(function (id) { if (id !== changedNumId) vals[id] = 0; });
    } else {
      var otherIds = ids.filter(function (id) { return id !== changedNumId; });
      var sumOthers = otherIds.reduce(function (s, id) { return s + vals[id]; }, 0);
      if (sumOthers <= 0) {
        // split remaining equally
        var each = Math.floor(remaining / otherIds.length);
        otherIds.forEach(function (id) { vals[id] = each; });
        // distribute remainder
        var rem = remaining - each * otherIds.length;
        for (var i = 0; i < rem; i++) vals[otherIds[i % otherIds.length]] += 1;
      } else {
        // scale others proportionally
        otherIds.forEach(function (id) {
          vals[id] = Math.round((vals[id] / sumOthers) * remaining);
        });
        // fix rounding to make total 100
        var total = ids.reduce(function (s, id) { return s + vals[id]; }, 0);
        var diff = 100 - total;
        if (diff !== 0) {
          // apply diff to the first other (or changed) to preserve sum
          var target = otherIds[0] || changedNumId;
          vals[target] = Math.max(0, vals[target] + diff);
        }
      }
    }
    // write back to DOM (both number and range inputs)
    ids.forEach(function (id) {
      var num = document.getElementById(id);
      var range = document.getElementById(id + '-range');
      if (num) num.value = vals[id];
      if (range) range.value = vals[id];
    });
    updatePhaseSummary(); save();
  }
  function bindLinked(rangeId, numId) {
    var r = document.getElementById(rangeId); var n = document.getElementById(numId);
    if (!r || !n) return;
    r.addEventListener('input', function () { adjustLinked(numId, Number(r.value)); });
    n.addEventListener('change', function () { var v = Math.max(0, Math.min(100, Number(n.value) || 0)); adjustLinked(numId, v); });
  }
  bindLinked('phase-up-range', 'phase-up'); bindLinked('phase-hold-range', 'phase-hold'); bindLinked('phase-down-range', 'phase-down');
  // save other controls on change
  ['load-rps', 'load-dur', 'load-mode', 'curve-type'].forEach(function (id) { var el = document.getElementById(id); if (!el) return; el.addEventListener('change', save); });
  // ensure summary updates
  updatePhaseSummary(); load(); updatePhaseSummary();
})();

// draw planned RPS curve into the small SVG
function drawCurve(schedule) {
  var svg = document.getElementById('load-curve');
  if (!svg) return;
  // clear
  while (svg.firstChild) svg.removeChild(svg.firstChild);
  if (!schedule || schedule.length === 0) return;
  var w = svg.getAttribute('width') * 1, h = svg.getAttribute('height') * 1;
  var max = Math.max.apply(null, schedule.concat([1]));
  var points = [];
  for (var i = 0; i < schedule.length; i++) {
    var x = (i / (schedule.length - 1)) * (w - 8) + 4;
    var y = h - Math.round((schedule[i] / max) * (h - 8)) - 4;
    points.push([x, y]);
  }
  // create path
  var ns = 'http://www.w3.org/2000/svg';
  var path = document.createElementNS(ns, 'path');
  var d = '';
  for (var i = 0; i < points.length; i++) {
    var p = points[i];
    if (i === 0) d += 'M ' + p[0] + ' ' + p[1]; else d += ' L ' + p[0] + ' ' + p[1];
  }
  path.setAttribute('d', d);
  path.setAttribute('stroke', '#7c3aed');
  path.setAttribute('fill', 'none');
  path.setAttribute('stroke-width', '2');
  path.setAttribute('stroke-opacity', '0.9');
  svg.appendChild(path);
  // fill under curve
  var poly = document.createElementNS(ns, 'path');
  var d2 = d + ' L ' + (points[points.length - 1][0]) + ' ' + (h - 2) + ' L ' + (points[0][0]) + ' ' + (h - 2) + ' Z';
  poly.setAttribute('d', d2);
  poly.setAttribute('fill', '#7c3aed');
  poly.setAttribute('fill-opacity', '0.08');
  svg.appendChild(poly);
}
