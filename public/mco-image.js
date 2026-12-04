/**
 * MCOimg chat images (im: and im3:) — detect, decode, draw.
 *
 * MCOimg packs a small palette image into one chat message as a prefix plus
 * Base91 text:
 *   im:   legacy v0/v1/v2 (version in the top two bits of the first byte)
 *   im3:  v3
 * im4: (vector drawings) is not handled here and stays plain text.
 *
 * The decoders are vendored unmodified in vendor/mcoimg-612357d/ (MIT, see its
 * README) and are only loaded once a message actually matches, so pages
 * without images download nothing extra.
 *
 * Safety: detection is strict (whole message, case-sensitive prefix, Base91
 * characters only, length cap) and runs before any decoding. Decoded images
 * are capped in size and drawn to a <canvas> only; nothing decoded is ever
 * written as HTML. Anything that fails stays as its original text.
 */
(function (root) {
  'use strict';

  var MCO_VENDOR_DIR = 'vendor/mcoimg-612357d/';
  var VENDOR_FILES = ['mcoimg-codec.global.js', 'mcoimg-v3-codec.global.js'];

  var PREFIX_V3 = 'im3:';
  var PREFIX_LEGACY = 'im:';
  var MAX_TEXT_LENGTH = 512;      // whole trimmed message, prefix included
  var MIN_PAYLOAD_CHARS = 5;      // shortest valid payloads are 4–5 bytes
  var MAX_DIMENSION = 256;        // both codecs reject larger, checked again here
  var MAX_PIXELS = 65536;
  var DISPLAY_MAX_PX = 192;       // longest side on screen
  var CACHE_MAX_ENTRIES = 64;
  var CACHE_MAX_PIXELS = 1048576; // ~4 MB of RGBA across all cached images
  var DYNAMIC_PROFILE_MIN = 9;    // profiles 9..15 index the shared 512-colour table

  // Same alphabet as both codecs' BASE91_ALPHABET.
  var BASE91_RE = /^[A-Za-z0-9!#$%&()*+,./:;<=>?@[\]^_`{|}~"]+$/;

  /**
   * Is this message exactly one MCOimg image this module can draw?
   * Returns { format: 'im3' | 'im', payload } or null. No decoding.
   */
  function detect(text) {
    if (typeof text !== 'string') return null;
    var t = text.trim();
    if (t.length > MAX_TEXT_LENGTH) return null;
    var format;
    if (t.indexOf(PREFIX_V3) === 0) format = 'im3';
    else if (t.indexOf(PREFIX_LEGACY) === 0) format = 'im';
    else return null;
    var payload = t.slice(format === 'im3' ? PREFIX_V3.length : PREFIX_LEGACY.length);
    if (payload.length < MIN_PAYLOAD_CHARS || !BASE91_RE.test(payload)) return null;
    return { format: format, payload: payload, text: t };
  }

  /**
   * Label for one-line previews (channel list). A truncated preview may end
   * in '…', so that is ignored before detecting.
   */
  function previewText(text) {
    if (typeof text !== 'string') return text;
    return detect(text.replace(/…$/, '')) ? '[Image]' : text;
  }

  // "Sender: message", split as channels.js and the server split it.
  var SENDER_SEPARATOR = ': ';
  var SENDER_MAX_CHARS = 50;

  /**
   * Find an image in a stored message text, which may carry its sender
   * ("Alice: im3:…"). Returns { sender, image } (sender '' when none) or null.
   * No decoding.
   */
  function findImage(text) {
    if (typeof text !== 'string') return null;
    if (detect(text)) return { sender: '', image: text.trim() };
    var idx = text.indexOf(SENDER_SEPARATOR);
    if (idx > 0 && idx < SENDER_MAX_CHARS) {
      var body = text.slice(idx + SENDER_SEPARATOR.length);
      if (detect(body)) return { sender: text.slice(0, idx), image: body.trim() };
    }
    return null;
  }

  /**
   * Label for a whole message text in one-line views (packet list, live
   * feed): "Alice: [Image]" or "[Image]"; any other text is returned as is.
   * Call it before truncating.
   */
  function labelText(text) {
    var hit = findImage(text);
    if (!hit) return text;
    return hit.sender ? hit.sender + SENDER_SEPARATOR + '[Image]' : '[Image]';
  }

  /**
   * Palette-indexed image → RGBA bytes. `palettes` is the MCOImg global (for
   * getPalette and the DynamicGlobal512 table); colours are 0xAARRGGBB.
   * Mirrors MCOImg.mcoImageToRgba, which v3 images cannot be passed to
   * directly because its MCOImage constructor validates against v2 rules.
   */
  function toRgba(image, palettes) {
    var dynamic = image.paletteProfile >= DYNAMIC_PROFILE_MIN;
    var table = dynamic ? palettes.DynamicGlobal512 : palettes.getPalette(image.paletteProfile);
    var n = image.width * image.height;
    var rgba = new Uint8ClampedArray(n * 4);
    var transparent = image.transparentColor == null ? -1 : image.transparentColor;
    for (var i = 0; i < n; i++) {
      var pixel = image.pixels[i];
      var color = table[pixel];
      if (color == null) color = 0xff000000;
      var o = i * 4;
      rgba[o] = (color >>> 16) & 0xff;
      rgba[o + 1] = (color >>> 8) & 0xff;
      rgba[o + 2] = color & 0xff;
      rgba[o + 3] = pixel === transparent ? 0 : (color >>> 24) & 0xff;
    }
    return rgba;
  }

  // --- Decode cache: bounded by entry count and by total pixels ------------
  var cache = new Map();
  var cachePixels = 0;

  function cacheGet(key) {
    if (!cache.has(key)) return undefined;
    var value = cache.get(key);
    cache.delete(key);          // re-insert: Map order is the LRU order
    cache.set(key, value);
    return value;
  }

  function cachePut(key, value) {
    var px = value ? value.width * value.height : 0;
    cache.set(key, value);
    cachePixels += px;
    while (cache.size > CACHE_MAX_ENTRIES || cachePixels > CACHE_MAX_PIXELS) {
      var oldestKey = cache.keys().next().value;
      var oldest = cache.get(oldestKey);
      cachePixels -= oldest ? oldest.width * oldest.height : 0;
      cache.delete(oldestKey);
    }
    return value;
  }

  function clearCache() {
    cache.clear();
    cachePixels = 0;
  }

  /**
   * Decode one message with already-loaded codecs ({ MCOImg, MCOImgV3 }).
   * Returns { format, width, height, rgba } or null (not an image, damaged,
   * or over the size caps). Results, failures included, are cached by text.
   */
  function decode(text, codecs) {
    var hit = detect(text);
    if (!hit || !codecs || !codecs.MCOImg) return null;
    var cached = cacheGet(hit.text);
    if (cached !== undefined) return cached;

    var result = null;
    try {
      var image;
      if (hit.format === 'im3') {
        if (!codecs.MCOImgV3) return null;
        image = new codecs.MCOImgV3.MCOImageV3Codec().decodeText(hit.text);
      } else {
        image = new codecs.MCOImg.MCOImageCodec().decode(hit.text);
      }
      var w = image.width, h = image.height;
      if (w >= 1 && h >= 1 && w <= MAX_DIMENSION && h <= MAX_DIMENSION &&
          w * h <= MAX_PIXELS && image.pixels.length === w * h) {
        result = { format: hit.format, width: w, height: h, rgba: toRgba(image, codecs.MCOImg) };
      }
    } catch (e) {
      result = null;            // damaged or unsupported: caller keeps the text
    }
    return cachePut(hit.text, result);
  }

  /** On-screen size: whole-number upscale for small images, longest side ≤ 192 px. */
  function displaySize(width, height) {
    var longest = Math.max(width, height);
    var scale = longest > DISPLAY_MAX_PX ? DISPLAY_MAX_PX / longest
      : Math.max(1, Math.floor(DISPLAY_MAX_PX / longest));
    return { width: Math.round(width * scale), height: Math.round(height * scale) };
  }

  // --- Loading the vendored codecs ----------------------------------------
  var loadPromise = null;

  function loadedCodecs(win) {
    return win.MCOImg && win.MCOImgV3 ? { MCOImg: win.MCOImg, MCOImgV3: win.MCOImgV3 } : null;
  }

  /**
   * Load both codec files once (in order) and resolve with { MCOImg, MCOImgV3 },
   * or null if they cannot be loaded. Later calls share the same promise;
   * a failed load is retried on the next call.
   */
  function loadCodecs(doc, win) {
    doc = doc || root.document;
    win = win || root;
    var ready = loadedCodecs(win);
    if (ready) return Promise.resolve(ready);
    if (loadPromise) return loadPromise;
    loadPromise = VENDOR_FILES.reduce(function (chain, file) {
      return chain.then(function () {
        return new Promise(function (resolve, reject) {
          var s = doc.createElement('script');
          s.src = MCO_VENDOR_DIR + file;
          s.async = false;
          s.onload = resolve;
          s.onerror = function () { reject(new Error('Failed to load ' + s.src)); };
          doc.head.appendChild(s);
        });
      });
    }, Promise.resolve()).then(function () {
      return loadedCodecs(win);
    }).catch(function (err) {
      console.warn('[mco-image] codec unavailable:', err.message);
      loadPromise = null;
      return null;
    });
    return loadPromise;
  }

  // --- DOM -----------------------------------------------------------------

  /**
   * Markup for a message body that is an image. The original text stays as
   * the fallback content until hydrate() swaps in a canvas.
   */
  function placeholderHtml(text, escapeHtml) {
    return '<span class="mco-image" data-mco-state="pending">' + escapeHtml(text) + '</span>';
  }

  function paint(el, decoded, doc) {
    var canvas = doc.createElement('canvas');
    canvas.width = decoded.width;
    canvas.height = decoded.height;
    var ctx = canvas.getContext('2d');
    if (!ctx) return false;
    var imageData = ctx.createImageData(decoded.width, decoded.height);
    imageData.data.set(decoded.rgba);
    ctx.putImageData(imageData, 0, 0);
    var size = displaySize(decoded.width, decoded.height);
    canvas.className = 'mco-image-canvas';
    canvas.style.width = size.width + 'px';   // height follows (CSS height: auto)
    canvas.setAttribute('role', 'img');
    canvas.setAttribute('aria-label', 'Image, ' + decoded.width + ' by ' + decoded.height + ' pixels');
    el.title = decoded.format + ' image, ' + decoded.width + '×' + decoded.height;
    el.textContent = '';
    el.appendChild(canvas);
    return true;
  }

  /**
   * Replace every pending .mco-image under `container` with its drawing.
   * Decoding waits for the codecs; images that fail keep their text.
   * Resolves with the number of images drawn.
   */
  function hydrate(container, deps) {
    deps = deps || {};
    var doc = deps.document || root.document;
    if (!container) return Promise.resolve(0);
    var pending = container.querySelectorAll('.mco-image[data-mco-state="pending"]');
    if (!pending.length) return Promise.resolve(0);
    var load = deps.loadCodecs || loadCodecs;
    return load(doc).then(function (codecs) {
      var drawn = 0;
      for (var i = 0; i < pending.length; i++) {
        var el = pending[i];
        if (!el.isConnected) continue;      // re-rendered while loading
        var decoded = codecs ? decode(el.textContent, codecs) : null;
        var ok = decoded ? paint(el, decoded, doc) : false;
        el.setAttribute('data-mco-state', ok ? 'drawn' : 'failed');
        if (ok) drawn++;
      }
      return drawn;
    });
  }

  root.CSMcoImage = {
    detect: detect,
    previewText: previewText,
    findImage: findImage,
    labelText: labelText,
    decode: decode,
    toRgba: toRgba,
    displaySize: displaySize,
    placeholderHtml: placeholderHtml,
    hydrate: hydrate,
    loadCodecs: loadCodecs,
    clearCache: clearCache,
    VENDOR_DIR: MCO_VENDOR_DIR,
    VENDOR_FILES: VENDOR_FILES,
    limits: {
      MAX_TEXT_LENGTH: MAX_TEXT_LENGTH,
      MAX_DIMENSION: MAX_DIMENSION,
      MAX_PIXELS: MAX_PIXELS,
      DISPLAY_MAX_PX: DISPLAY_MAX_PX,
      CACHE_MAX_ENTRIES: CACHE_MAX_ENTRIES,
      CACHE_MAX_PIXELS: CACHE_MAX_PIXELS,
    },
  };
})(typeof window !== 'undefined' ? window : globalThis);
