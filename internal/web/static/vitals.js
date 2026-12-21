// Core Web Vitals with the standard PerformanceObserver API (no library),
// sent once when the tab is hidden. INP is approximated as the longest
// interaction seen during the page view. Nothing identifying is sent.
(function () {
  if (!('PerformanceObserver' in window) || !navigator.sendBeacon) return;
  var m = {}, cls = 0, sent = false;
  function obs(type, cb, extra) {
    try {
      var o = { type: type, buffered: true };
      if (extra) for (var k in extra) o[k] = extra[k];
      new PerformanceObserver(function (l) { cb(l.getEntries()); }).observe(o);
    } catch (e) { }
  }
  obs('largest-contentful-paint', function (es) { var e = es[es.length - 1]; if (e) m.LCP = e.startTime; });
  obs('layout-shift', function (es) { es.forEach(function (e) { if (!e.hadRecentInput) cls += e.value; }); m.CLS = cls; });
  obs('paint', function (es) { es.forEach(function (e) { if (e.name === 'first-contentful-paint') m.FCP = e.startTime; }); });
  obs('navigation', function (es) { var e = es[0]; if (e && e.responseStart > 0) m.TTFB = e.responseStart; });
  obs('event', function (es) { es.forEach(function (e) { if (e.interactionId && (m.INP === undefined || e.duration > m.INP)) m.INP = e.duration; }); }, { durationThreshold: 40 });
  document.addEventListener('visibilitychange', function () {
    if (document.visibilityState !== 'hidden' || sent) return;
    if (m.CLS === undefined) m.CLS = 0;
    if (!Object.keys(m).length) return;
    sent = true;
    navigator.sendBeacon('/api/vitals', new Blob([JSON.stringify({ metrics: m })], { type: 'application/json' }));
  });
})();
