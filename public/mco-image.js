/**
 * MCOimg chat images (im:, im3:, im4:) — detect, decode, draw.
 *
 * MCOimg packs a small image into one chat message as a prefix plus Base91
 * text:
 *   im:   legacy v0/v1/v2 palette image (version in the top two bits)
 *   im3:  v3 palette image
 *   im4:  v4 drawing (figures, text, raster layers), drawn as vectors
 *
 * The decoders are vendored unmodified: vendor/mcoimg-612357d/ (im:, im3:;
 * MIT) and vendor/mcoimg-v4-meshmonitor-75899c7/ (im4:; BSD-3 and MIT), see
 * their READMEs. Each is only loaded once a message of its format appears,
 * so pages without images download nothing extra.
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
  var V4_VENDOR_DIR = 'vendor/mcoimg-v4-meshmonitor-75899c7/';
  var V4_VENDOR_FILES = ['mcoimg-v4.global.js'];

  var PREFIX_V4 = 'im4:';
  var PREFIX_V3 = 'im3:';
  var PREFIX_LEGACY = 'im:';
  var MAX_TEXT_LENGTH = 512;      // whole trimmed message, prefix included
  var MIN_PAYLOAD_CHARS = 5;      // shortest valid payloads are 4–5 bytes
  var MAX_DIMENSION = 256;        // all codecs reject larger, checked again here
  var MAX_PIXELS = 65536;
  var DISPLAY_MAX_PX = 192;       // longest side on screen
  var DISPLAY_TEXT_MAX_PX = 256;  // im4 drawings with text, so captions stay readable
  var MAX_DEVICE_SCALE = 3;       // im4 draws at device resolution, up to 3x
  var ARIA_CAPTION_MAX = 300;
  var CACHE_MAX_ENTRIES = 64;
  var CACHE_MAX_PIXELS = 1048576; // ~4 MB of RGBA across all cached images
  var DYNAMIC_PROFILE_MIN = 9;    // profiles 9..15 index the shared 512-colour table

  // Same alphabet as both codecs' BASE91_ALPHABET.
  var BASE91_RE = /^[A-Za-z0-9!#$%&()*+,./:;<=>?@[\]^_`{|}~"]+$/;

  /**
   * Is this message exactly one MCOimg image this module can draw?
   * Returns { format: 'im4' | 'im3' | 'im', payload, text } or null. No decoding.
   */
  function detect(text) {
    if (typeof text !== 'string') return null;
    var t = text.trim();
    if (t.length > MAX_TEXT_LENGTH) return null;
    var format, prefix;
    if (t.indexOf(PREFIX_V4) === 0) { format = 'im4'; prefix = PREFIX_V4; }
    else if (t.indexOf(PREFIX_V3) === 0) { format = 'im3'; prefix = PREFIX_V3; }
    else if (t.indexOf(PREFIX_LEGACY) === 0) { format = 'im'; prefix = PREFIX_LEGACY; }
    else return null;
    var payload = t.slice(prefix.length);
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

  function withinCaps(w, h) {
    return w >= 1 && h >= 1 && w <= MAX_DIMENSION && h <= MAX_DIMENSION && w * h <= MAX_PIXELS;
  }

  /**
   * im4 drawing → { format: 'im4', width, height, document, captions } or
   * null. The decoder enforces its own complexity limits (figures, path
   * points, text, raster layers) and throws on anything damaged, newer or
   * too large.
   */
  function decodeV4(text, v4) {
    try {
      var doc = v4.decodeV4Text(text).document;
      if (!doc || !withinCaps(doc.width, doc.height)) return null;
      return { format: 'im4', width: doc.width, height: doc.height, document: doc, captions: v4.collectV4Captions(doc) };
    } catch (e) {
      return null;              // damaged, unsupported or too complex: caller keeps the text
    }
  }

  /**
   * Decode one message with already-loaded codecs ({ MCOImg, MCOImgV3 } for
   * im:/im3:, { MCOImgV4 } for im4:). Returns { format, width, height, rgba }
   * (im4: { format, width, height, document, captions }) or null (not an
   * image, damaged, or over the size caps). Results, failures included, are
   * cached by text.
   */
  function decode(text, codecs) {
    var hit = detect(text);
    if (!hit || !codecs) return null;
    if (hit.format === 'im4' ? !codecs.MCOImgV4 : !codecs.MCOImg) return null;
    var cached = cacheGet(hit.text);
    if (cached !== undefined) return cached;
    if (hit.format === 'im4') return cachePut(hit.text, decodeV4(hit.text, codecs.MCOImgV4));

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
      if (withinCaps(w, h) && image.pixels.length === w * h) {
        result = { format: hit.format, width: w, height: h, rgba: toRgba(image, codecs.MCOImg) };
      }
    } catch (e) {
      result = null;            // damaged or unsupported: caller keeps the text
    }
    return cachePut(hit.text, result);
  }

  /**
   * On-screen size: whole-number upscale for small images, longest side at
   * most maxPx (default 192 px).
   */
  function displaySize(width, height, maxPx) {
    maxPx = maxPx || DISPLAY_MAX_PX;
    var longest = Math.max(width, height);
    var scale = longest > maxPx ? maxPx / longest
      : Math.max(1, Math.floor(maxPx / longest));
    return { width: Math.round(width * scale), height: Math.round(height * scale) };
  }

  // --- Loading the vendored codecs ----------------------------------------

  // Load `files` from `dir` once, in order, then resolve with ready(win), or
  // null if they cannot be loaded. Calls share one promise per set; a failed
  // load is retried on the next call.
  function scriptLoader(dir, files, ready) {
    var promise = null;
    return function (doc, win) {
      doc = doc || root.document;
      win = win || root;
      var codecs = ready(win);
      if (codecs) return Promise.resolve(codecs);
      if (promise) return promise;
      promise = files.reduce(function (chain, file) {
        return chain.then(function () {
          return new Promise(function (resolve, reject) {
            var s = doc.createElement('script');
            s.src = dir + file;
            s.async = false;
            s.onload = resolve;
            s.onerror = function () { reject(new Error('Failed to load ' + s.src)); };
            doc.head.appendChild(s);
          });
        });
      }, Promise.resolve()).then(function () {
        return ready(win);
      }).catch(function (err) {
        console.warn('[mco-image] codec unavailable:', err.message);
        promise = null;
        return null;
      });
      return promise;
    };
  }

  /** im:/im3: codecs → { MCOImg, MCOImgV3 } or null. */
  var loadCodecs = scriptLoader(MCO_VENDOR_DIR, VENDOR_FILES, function (win) {
    return win.MCOImg && win.MCOImgV3 ? { MCOImg: win.MCOImg, MCOImgV3: win.MCOImgV3 } : null;
  });

  /** im4: decoder → { MCOImgV4 } or null. */
  var loadV4Codec = scriptLoader(V4_VENDOR_DIR, V4_VENDOR_FILES, function (win) {
    return win.MCOImgV4 ? { MCOImgV4: win.MCOImgV4 } : null;
  });

  // --- DOM -----------------------------------------------------------------

  /**
   * Markup for a message body that is an image. The original text stays as
   * the fallback content until hydrate() swaps in a canvas.
   */
  function placeholderHtml(text, escapeHtml) {
    return '<span class="mco-image" data-mco-state="pending">' + escapeHtml(text) + '</span>';
  }

  function captionLabel(captions) {
    var text = captions.join('; ');
    return text.length > ARIA_CAPTION_MAX ? text.slice(0, ARIA_CAPTION_MAX) + '…' : text;
  }

  // im4: vectors drawn at device resolution, fitted to the display size.
  function paintV4(el, decoded, doc, win, v4) {
    var w = decoded.width, h = decoded.height;
    var hasText = decoded.captions.length > 0;
    var size = displaySize(w, h, hasText ? DISPLAY_TEXT_MAX_PX : DISPLAY_MAX_PX);
    var dpr = Math.min(Math.max((win && win.devicePixelRatio) || 1, 1), MAX_DEVICE_SCALE);
    var canvas = doc.createElement('canvas');
    canvas.width = Math.max(1, Math.round(size.width * dpr));
    canvas.height = Math.max(1, Math.round(size.width * dpr * h / w));
    var ctx = canvas.getContext('2d');
    if (!ctx) return false;
    canvas.className = 'mco-image-canvas mco-image-vector';
    canvas.style.width = size.width + 'px';   // height follows (CSS height: auto)
    canvas.setAttribute('role', 'img');
    canvas.setAttribute('aria-label', 'Drawing, ' + w + ' by ' + h +
      (hasText ? ', text: ' + captionLabel(decoded.captions) : ''));
    var original = el.textContent;
    el.textContent = '';
    el.appendChild(canvas);       // attached first: the font comes from the page
    try {
      var style = win && win.getComputedStyle ? win.getComputedStyle(canvas) : null;
      v4.paintMcoImageV4(ctx, decoded.document, {
        pixelWidth: canvas.width,
        pixelHeight: canvas.height,
        fontFamily: (style && style.fontFamily) || 'sans-serif',
      });
    } catch (e) {
      el.textContent = original;  // keep the text, as for any failed image
      return false;
    }
    el.title = 'im4 drawing, ' + w + '×' + h;
    return true;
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
    var win = deps.window || root;
    if (!container) return Promise.resolve(0);
    var pending = container.querySelectorAll('.mco-image[data-mco-state="pending"]');
    if (!pending.length) return Promise.resolve(0);
    // Load only the codecs the pending images need.
    var needV4 = false, needBase = false;
    for (var j = 0; j < pending.length; j++) {
      var hit = detect(pending[j].textContent);
      if (hit && hit.format === 'im4') needV4 = true; else needBase = true;
    }
    var loadBase = deps.loadCodecs || loadCodecs;
    var loadV4 = deps.loadV4Codec || loadV4Codec;
    return Promise.all([
      needBase ? loadBase(doc) : null,
      needV4 ? loadV4(doc) : null,
    ]).then(function (loaded) {
      var codecs = Object.assign({}, loaded[0] || {}, loaded[1] || {});
      var drawn = 0;
      for (var i = 0; i < pending.length; i++) {
        var el = pending[i];
        if (!el.isConnected) continue;      // re-rendered while loading
        var decoded = decode(el.textContent, codecs);
        var ok = false;
        if (decoded) {
          ok = decoded.format === 'im4' ? paintV4(el, decoded, doc, win, codecs.MCOImgV4) : paint(el, decoded, doc);
        }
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
    loadV4Codec: loadV4Codec,
    clearCache: clearCache,
    VENDOR_DIR: MCO_VENDOR_DIR,
    VENDOR_FILES: VENDOR_FILES,
    V4_VENDOR_DIR: V4_VENDOR_DIR,
    V4_VENDOR_FILES: V4_VENDOR_FILES,
    limits: {
      MAX_TEXT_LENGTH: MAX_TEXT_LENGTH,
      MAX_DIMENSION: MAX_DIMENSION,
      MAX_PIXELS: MAX_PIXELS,
      DISPLAY_MAX_PX: DISPLAY_MAX_PX,
      DISPLAY_TEXT_MAX_PX: DISPLAY_TEXT_MAX_PX,
      CACHE_MAX_ENTRIES: CACHE_MAX_ENTRIES,
      CACHE_MAX_PIXELS: CACHE_MAX_PIXELS,
    },
  };
})(typeof window !== 'undefined' ? window : globalThis);
