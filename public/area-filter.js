/* === CoreScope — area-filter.js (single-select area filter component) === */
'use strict';

(function () {
  var LS_KEY = 'meshcore-area-filter';
  var _areas = [];       // [{key, label}, ...]
  var _selected = null;  // selected area key string, or null = all
  var _listeners = [];
  var _container = null;
  var _areasRequest = null;

  function loadFromStorage() {
    try {
      var v = localStorage.getItem(LS_KEY);
      if (v) return v;
    } catch (e) {}
    return null;
  }

  function saveToStorage() {
    if (!_selected) {
      localStorage.removeItem(LS_KEY);
    } else {
      localStorage.setItem(LS_KEY, _selected);
    }
  }

  _selected = loadFromStorage();

  function fetchAreas() {
    if (!_areasRequest) {
      _areasRequest = CSApi.fetch('/api/config/areas')
        .then(function (r) { return r.ok === false ? null : r.json(); })
        .then(function (data) {
          if (!Array.isArray(data)) throw new Error('Invalid area catalogue');
          _areas = data;
          return true;
        }).catch(function () {
          _areasRequest = null; // Let the next view retry.
          return false;
        });
    }
    return _areasRequest;
  }

  function getSelected() { return _container && _container._viewArea !== undefined ? _container._viewArea : _selected; }
  function getAreaParam() { return getSelected() || ''; }
  function areaQueryString() {
    var area = getAreaParam();
    return area ? '&area=' + encodeURIComponent(area) : '';
  }

  function triggerLabel() {
    var selected = getSelected();
    if (!selected) return 'Area: All ▾';
    var area = _areas.find(function (a) { return a.key === selected; });
    return 'Area: ' + (area ? area.label : selected) + ' ▾';
  }

  // Drops the outside-click listener a render() put on document. It closes
  // over the container, so a page that leaves it behind pins that page's
  // whole detached DOM for the life of the tab.
  function release(container) {
    if (container && container._areaCleanup) { container._areaCleanup(); container._areaCleanup = null; }
  }

  function render(container) {
    if (_container && _container !== container) release(_container);
    _container = container;
    if (_areas.length === 0) {
      container.innerHTML = '';
      container.style.display = 'none';
      return;
    }
    container.style.display = '';

    release(container);

    var html = '<div class="region-dropdown-wrap" role="group" aria-label="Area filter">';
    html += '<button class="region-dropdown-trigger" aria-haspopup="listbox" aria-expanded="false"></button>';
    html += '<div class="region-dropdown-menu area-dropdown-menu" role="listbox" aria-label="Select area" hidden>';
    var selected = getSelected();
    html += '<button class="region-dropdown-item area-dropdown-item' + (!selected ? ' area-item-active' : '') +
      '" data-area="__all__">All</button>';
    _areas.forEach(function (a) {
      var active = selected === a.key;
      html += '<button class="region-dropdown-item area-dropdown-item' + (active ? ' area-item-active' : '') +
        '" data-area="' + a.key + '">' + a.label + '</button>';
    });
    html += '</div></div>';
    container.innerHTML = html;

    var trigger = container.querySelector('.region-dropdown-trigger');
    trigger.textContent = triggerLabel();
    var menu = container.querySelector('.area-dropdown-menu');

    trigger.onclick = function (e) {
      e.stopPropagation();
      var open = !menu.hidden;
      menu.hidden = open;
      trigger.setAttribute('aria-expanded', String(!open));
    };

    menu.onclick = function (e) {
      var btn = e.target.closest('[data-area]');
      if (!btn) return;
      var next = (btn.dataset.area === '__all__') ? null : btn.dataset.area;
      if (container._viewArea !== undefined) container._viewArea = next;
      else {
        _selected = next;
        saveToStorage();
      }
      render(container);
      _listeners.forEach(function (fn) { fn(next); });
    };

    function onDocClick(e) {
      if (!container.contains(e.target)) {
        menu.hidden = true;
        trigger.setAttribute('aria-expanded', 'false');
      }
    }
    document.addEventListener('click', onDocClick, true);
    container._areaCleanup = function () {
      document.removeEventListener('click', onDocClick, true);
    };
  }

  function onChange(fn) { _listeners.push(fn); return fn; }
  function offChange(fn) { _listeners = _listeners.filter(function (f) { return f !== fn; }); }

  // A shared map can supply a view-local area (null means All) without changing the saved selection.
  async function initFilter(container, viewArea) {
    if (_container && _container !== container) release(_container);
    // A linked area takes effect only after it has been found in the catalogue.
    container._viewArea = viewArea === undefined ? undefined : null;
    _container = container;
    var loaded = await fetchAreas();
    // The page may have been torn down (destroy) while areas were loading.
    if (_container !== container) return false;
    if (!loaded) {
      release(container);
      container.style.display = '';
      var active = getSelected();
      container.textContent = active ? 'Area filter unavailable. Showing saved area “' + active + '”.' : 'Area filter unavailable. Showing all areas.';
      return false;
    }
    var key = viewArea === undefined ? _selected : viewArea;
    if (key && !_areas.some(function (a) { return a.key === key; })) {
      if (viewArea === undefined) {
        _selected = null;
        saveToStorage();
      }
    } else {
      container._viewArea = viewArea;
    }
    render(container);
    return true;
  }

  /** Release the document listener and references held for `container`
   *  (default: the current one). Call from a page's destroy(). */
  function destroy(container) {
    var c = container || _container;
    release(c);
    if (!container || container === _container) _container = null;
  }

  window.AreaFilter = {
    init: initFilter,
    render: render,
    destroy: destroy,
    getSelected: getSelected,
    getAreaParam: getAreaParam,
    areaQueryString: areaQueryString,
    onChange: onChange,
    offChange: offChange,
  };
})();
