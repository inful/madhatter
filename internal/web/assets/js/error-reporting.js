// Reports the browser's failures to the server, which forwards them
// to the error tracker.
//
// Nothing in here may throw: a reporter that breaks the page it is
// reporting on is worse than a page that silently misbehaves.
(function () {
  if (window.__madhatterErrorReporting) return;
  window.__madhatterErrorReporting = true;

  function report(payload) {
    try {
      var body = JSON.stringify(payload);
      if (navigator.sendBeacon) {
        // sendBeacon survives the page going away, which is exactly
        // the failure that is easiest to lose: the one that happens
        // while the page is unloading.
        navigator.sendBeacon('/errreport', new Blob([body], { type: 'application/json' }));
        return;
      }
      fetch('/errreport', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: body,
        keepalive: true
      });
    } catch (e) {
      /* never let reporting break the page */
    }
  }

  // The browser's error name ("TypeError") and its message travel
  // apart, so the tracker can title the failure the way the browser
  // named it.
  function detailsOf(error, fallback) {
    var name = '';
    var message = fallback || '';
    if (error) {
      if (error.name) name = String(error.name);
      if (error.message) message = String(error.message);
      else if (typeof error === 'string') message = error;
    }
    return { name: name, message: message };
  }

  window.addEventListener('error', function (event) {
    var error = event.error;
    var details = detailsOf(error, event.message || 'Unknown error');
    report({
      kind: 'error',
      name: details.name,
      message: details.message,
      source: event.filename || '',
      line: event.lineno || 0,
      column: event.colno || 0,
      stack: (error && error.stack) || '',
      url: window.location.href
    });
  });

  window.addEventListener('unhandledrejection', function (event) {
    var details = detailsOf(event.reason, 'Unhandled promise rejection');
    report({
      kind: 'unhandledrejection',
      name: details.name,
      message: details.message,
      stack: (event.reason && event.reason.stack) || '',
      url: window.location.href
    });
  });

  // HTMX reports its own failures as events: a request that never
  // arrived, a response the server refused, a request that timed out.
  // They bubble, so the document hears them even on a page that has
  // not finished loading.
  document.addEventListener('htmx:sendError', function () {
    report({ kind: 'htmx:sendError', message: 'The request did not reach the server.', url: window.location.href });
  });
  document.addEventListener('htmx:responseError', function () {
    report({ kind: 'htmx:responseError', message: 'The server refused the request.', url: window.location.href });
  });
  document.addEventListener('htmx:timeout', function () {
    report({ kind: 'htmx:timeout', message: 'The request timed out.', url: window.location.href });
  });
})();
