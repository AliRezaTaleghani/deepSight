// Release radar panel. The lookup is a fetch from this page, so HVO's
// browser telemetry starts the trace here and the server continues it.
(function () {
  var table = document.querySelector('#radar-table tbody');
  if (!table) return;
  var note = document.getElementById('radar-trace');
  var intro = note ? note.textContent : '';
  var refresh = document.getElementById('radar-refresh');
  var cold = document.getElementById('radar-cold');

  function cell(text, cls) {
    var td = document.createElement('td');
    if (cls) td.className = cls;
    td.textContent = text == null ? '' : text;
    return td;
  }

  function badge(result) {
    var td = document.createElement('td');
    var b = document.createElement('span');
    b.className = 'badge ' + ({ hit: 'badge-ok', miss: 'badge-info', stale: 'badge-warn', error: 'badge-bad' }[result] || 'badge-off');
    b.textContent = result;
    td.appendChild(b);
    return td;
  }

  function render(data) {
    table.textContent = '';
    (data.projects || []).forEach(function (p) {
      var tr = document.createElement('tr');
      tr.appendChild(cell(p.name));
      var v = document.createElement('td'); v.className = 'mono';
      if (p.url && /^https:\/\//.test(p.url)) {
        var a = document.createElement('a'); a.href = p.url; a.target = '_blank'; a.rel = 'noopener';
        a.textContent = p.version; v.appendChild(a);
      } else { v.textContent = p.version || '–'; }
      if (p.error) v.title = p.error;
      tr.appendChild(v);
      tr.appendChild(cell(p.published ? new Date(p.published).toLocaleDateString() : '', 'muted small'));
      tr.appendChild(badge(p.result));
      tr.appendChild(cell(p.latency_ms));
      tr.appendChild(cell(p.source, 'muted small'));
      table.appendChild(tr);
    });
    if (!note) return;
    note.textContent = '';
    var hits = (data.projects || []).filter(function (p) { return p.result === 'hit'; }).length;
    note.appendChild(document.createTextNode(hits + ' of ' + (data.projects || []).length + ' from the cache, ' + data.took_ms + ' ms in all. '));
    if (data.trace_id) {
      note.appendChild(document.createTextNode('Trace '));
      var b = document.createElement('button');
      b.type = 'button'; b.className = 'linkbtn mono trace-id';
      b.setAttribute('data-trace', data.trace_id); b.title = data.trace_id + ' (click to copy)';
      b.textContent = data.trace_id.slice(0, 8);
      note.appendChild(b);
      note.appendChild(document.createTextNode(': find it in HVO under Traces.'));
    } else {
      note.appendChild(document.createTextNode(intro));
    }
  }

  function load() {
    refresh.disabled = true;
    return fetch('/api/radar', { cache: 'no-store' })
      .then(function (r) { return r.json(); })
      .then(render)
      .catch(function (e) { if (note) note.textContent = 'Lookup failed: ' + e; })
      .finally(function () { refresh.disabled = false; });
  }

  refresh.addEventListener('click', load);
  cold.addEventListener('click', function () {
    cold.disabled = true;
    fetch('/api/radar/cold', { method: 'POST' })
      .then(function (r) { return r.json().then(function (j) { return { ok: r.ok, body: j }; }); })
      .then(function (res) {
        if (!res.ok) { if (note) note.textContent = res.body.error || 'Could not clear the cache.'; return; }
        return load();
      })
      .finally(function () { setTimeout(function () { cold.disabled = false; }, 1500); });
  });
  load();
})();
