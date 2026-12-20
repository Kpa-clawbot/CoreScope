'use strict';

// Resource errors do not bubble. Capture only the shell scripts that opt in.
document.addEventListener('error', function (event) {
  const script = event.target;
  if (script instanceof HTMLScriptElement && script.hasAttribute('data-report-load-error')) {
    console.error('Failed to load:', script.src);
  }
}, true);
