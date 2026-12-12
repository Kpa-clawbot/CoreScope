/* CSPageTabs: the row of tab links a page with sections shows below its
 * title (#/admin, #/account). Each tab is a .tab-btn link to
 * <base>?tab=<id>; the active one is marked active and aria-current, so the
 * tab is in the address (deep links, back button, middle-click). The page
 * decides what a click does: admin.js lets the router re-render, account.js
 * switches its panels in place. */
(function () {
  'use strict';
  // html(tabs, active, o): tabs is [{ id, label }], active the selected id.
  // o.base is the page hash ('#/account'), o.label the nav's aria-label;
  // optional o.className adds a class to the nav and o.idPrefix gives each
  // link the id <idPrefix>-<tab id>.
  function html(tabs, active, o) {
    var out = '<nav class="page-tabs' + (o.className ? ' ' + o.className : '') + '"' +
      (o.id ? ' id="' + escapeHtml(o.id) + '"' : '') + ' aria-label="' + escapeHtml(o.label) + '">';
    tabs.forEach(function (t) {
      var on = t.id === active;
      out += '<a ' + (o.idPrefix ? 'id="' + escapeHtml(o.idPrefix + '-' + t.id) + '" ' : '') + 'data-tab="' + escapeHtml(t.id) + '" ' +
        'class="tab-btn' + (on ? ' active' : '') + '" href="' + escapeHtml(o.base + '?tab=' + t.id) + '"' +
        (on ? ' aria-current="page"' : '') + '>' + escapeHtml(t.label) + '</a>';
    });
    return out + '</nav>';
  }
  window.CSPageTabs = { html: html };
})();
