/**
 * MCOimg chat images (im:, im3:, im4:, imN:) — detect, decode, draw.
 *
 * MCOimg packs a small image into one chat message as a prefix plus Base91
 * text:
 *   im:   legacy v0/v1/v2 palette image (version in the top two bits)
 *   im3:  v3 palette image
 *   im4:  v4 drawing (figures, text, raster layers), drawn as vectors; it may
 *         be a reply, naming the message it answers
 *   imN:  any other MCOimg revision (N = 0..15): shown as an "unsupported
 *         image format" note, as MCO Advanced and MeshCore One do, so a newer
 *         sender's picture does not read as garbage text
 *
 * The decoders are vendored unmodified: vendor/mcoimg-meshmonitor-46a0d4b/
 * (im3:, im4:; BSD-3 and MIT) and vendor/mcoimg-612357d/ (legacy im: and its
 * palettes; MIT), see their READMEs. Each is only loaded once a message of
 * its format appears, so pages without images download nothing extra.
 *
 * Safety: detection is strict (whole message, case-sensitive prefix, Base91
 * characters only, length cap) and runs before any decoding. Decoded images
 * are capped in size and drawn to a <canvas> only; nothing decoded is ever
 * written as HTML (the reply name and the original text are set as
 * textContent). An image that fails to decode shows "Damaged image"; its
 * original text stays one click away ("Text" button) and in the title.
 */
(function (root) {
  'use strict';

  var MCO_VENDOR_DIR = 'vendor/mcoimg-612357d/';
  var VENDOR_FILES = ['mcoimg-codec.global.js'];
  var MM_VENDOR_DIR = 'vendor/mcoimg-meshmonitor-46a0d4b/';
  var MM_VENDOR_FILES = ['mcoimg-meshmonitor.global.js'];

  var MAX_TEXT_LENGTH = 512;      // whole trimmed message, prefix included
  var MIN_PAYLOAD_CHARS = 5;      // shortest valid payloads are 4–5 bytes
  var MAX_REVISION = 15;          // the revision is the low nibble of 0x1N
  var MAX_DIMENSION = 256;        // all codecs reject larger, checked again here
  var MAX_PIXELS = 65536;
  var DISPLAY_MAX_PX = 192;       // longest side on screen
  var DISPLAY_TEXT_MAX_PX = 256;  // im4 drawings with text, so captions stay readable
  var MAX_DEVICE_SCALE = 3;       // im4 draws at device resolution, up to 3x
  var ARIA_CAPTION_MAX = 300;
  var TITLE_TEXT_MAX = 160;       // original text shown in the tooltip
  var CACHE_MAX_ENTRIES = 64;
  var CACHE_MAX_PIXELS = 1048576; // ~4 MB of RGBA across all cached images
  var DYNAMIC_PROFILE_MIN = 9;    // profiles 9..15 index the shared 512-colour table

  var LABEL_UNSUPPORTED = 'Unsupported image format';
  var LABEL_DAMAGED = 'Damaged image';

  // "im:" or "im<N>:" with N a decimal 0..15 without a leading zero.
  var PREFIX_RE = /^im(?:([1-9]?[0-9]))?:/;
  // Same alphabet as every codec's BASE91_ALPHABET.
  var BASE91_RE = /^[A-Za-z0-9!#$%&()*+,./:;<=>?@[\]^_`{|}~"]+$/;

  /**
   * Is this message exactly one MCOimg image? Returns
   * { format: 'im' | 'im3' | 'im4' | 'imN', revision, supported, payload, text }
   * (revision null for 'im'; supported false for a revision without a
   * decoder) or null. No decoding.
   */
  function detect(text) {
    if (typeof text !== 'string') return null;
    var t = text.trim();
    if (t.length > MAX_TEXT_LENGTH || t.charCodeAt(0) !== 105 /* i */) return null;
    var m = PREFIX_RE.exec(t);
    if (!m) return null;
    var revision = m[1] === undefined ? null : Number(m[1]);
    if (revision !== null && revision > MAX_REVISION) return null;
    var payload = t.slice(m[0].length);
    if (payload.length < MIN_PAYLOAD_CHARS || !BASE91_RE.test(payload)) return null;
    var format = revision === null ? 'im' : 'im' + revision;
    var supported = revision === null || revision === 3 || revision === 4;
    return { format: format, revision: revision, supported: supported, payload: payload, text: t };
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
   * Legacy (im:) palette-indexed image → RGBA bytes. `palettes` is the MCOImg
   * global (getPalette and the DynamicGlobal512 table); colours are
   * 0xAARRGGBB. Mirrors MCOImg.mcoImageToRgba.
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
   * Why a decode failed, as MeshMonitor's decode.ts reports it: 'too
   * complex', 'unsupported', 'invalid' (damaged), or 'unexpected' (a bug,
   * not bad input). `lib` is the codec global whose error classes apply.
   */
  function failureClass(err, lib) {
    function is(name) { return !!(lib && typeof lib[name] === 'function' && err instanceof lib[name]); }
    if (is('McoImageV4TooLargeError') || is('MCOImageTooLargeError')) return 'too complex';
    if (is('McoImageV4UnsupportedFormatError') || is('MCOImageV3NotImplementedError')) return 'unsupported';
    if (is('McoImageV4CodecError') || is('McoImageV3CodecError') || is('MCOImageCodecError')) return 'invalid';
    return 'unexpected';
  }

  function logFailure(format, reason, err) {
    if (typeof console === 'undefined' || typeof console.debug !== 'function') return;
    if (reason === 'unexpected') console.debug('[mco-image] ' + format + ': unexpected decode failure', err);
    else console.debug('[mco-image] ' + format + ': ' + reason + (err && err.message ? ' (' + err.message + ')' : ''));
  }

  /**
   * im4 drawing → { format: 'im4', width, height, document, captions,
   * targetName } or null. targetName is the name a reply drawing answers
   * (null otherwise). The decoder enforces its own complexity limits
   * (figures, path points, text, raster layers) and throws on anything
   * damaged, newer or too large.
   */
  function decodeV4(text, mm) {
    try {
      var body = mm.decodeV4Text(text);
      var doc = body.document;
      if (!doc || !withinCaps(doc.width, doc.height)) {
        logFailure('im4', 'too large', null);
        return null;
      }
      var target = typeof body.targetName === 'string' && body.targetName ? body.targetName : null;
      return {
        format: 'im4', width: doc.width, height: doc.height, document: doc,
        captions: mm.collectV4Captions(doc), targetName: target,
      };
    } catch (e) {
      logFailure('im4', failureClass(e, mm), e);
      return null;
    }
  }

  function decodeV3(text, mm) {
    try {
      var image = mm.decodeV3Text(text);
      if (!withinCaps(image.width, image.height) || image.pixels.length !== image.width * image.height) {
        logFailure('im3', 'too large', null);
        return null;
      }
      return { format: 'im3', width: image.width, height: image.height, rgba: mm.v3ToRgba(image) };
    } catch (e) {
      logFailure('im3', failureClass(e, mm), e);
      return null;
    }
  }

  function decodeLegacy(text, legacy) {
    try {
      var image = new legacy.MCOImageCodec().decode(text);
      if (!withinCaps(image.width, image.height) || image.pixels.length !== image.width * image.height) {
        logFailure('im', 'too large', null);
        return null;
      }
      return { format: 'im', width: image.width, height: image.height, rgba: toRgba(image, legacy) };
    } catch (e) {
      logFailure('im', failureClass(e, legacy), e);
      return null;
    }
  }

  /** Is the codec this detected image needs among `codecs`? */
  function hasCodec(hit, codecs) {
    if (!codecs || !hit.supported) return false;
    return hit.format === 'im' ? !!codecs.MCOImg : !!codecs.MCOImgMeshMonitor;
  }

  /**
   * Decode one message with already-loaded codecs ({ MCOImg } for im:,
   * { MCOImgMeshMonitor } for im3:/im4:). Returns { format, width, height,
   * rgba } (im4: { format, width, height, document, captions, targetName })
   * or null (not an image, a revision without a decoder, codec missing,
   * damaged, or over the size caps). Results, failures included, are cached
   * by text.
   */
  function decode(text, codecs) {
    var hit = detect(text);
    if (!hit || !hasCodec(hit, codecs)) return null;
    var cached = cacheGet(hit.text);
    if (cached !== undefined) return cached;
    var result;
    if (hit.format === 'im4') result = decodeV4(hit.text, codecs.MCOImgMeshMonitor);
    else if (hit.format === 'im3') result = decodeV3(hit.text, codecs.MCOImgMeshMonitor);
    else result = decodeLegacy(hit.text, codecs.MCOImg);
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

  /** Legacy im: codec → { MCOImg } or null. */
  var loadCodecs = scriptLoader(MCO_VENDOR_DIR, VENDOR_FILES, function (win) {
    return win.MCOImg ? { MCOImg: win.MCOImg } : null;
  });

  /** im3:/im4: decoders → { MCOImgMeshMonitor } or null. */
  var loadMeshMonitorCodec = scriptLoader(MM_VENDOR_DIR, MM_VENDOR_FILES, function (win) {
    return win.MCOImgMeshMonitor ? { MCOImgMeshMonitor: win.MCOImgMeshMonitor } : null;
  });

  // --- DOM -----------------------------------------------------------------

  /**
   * Markup for a message body that is an image. The original text stays as
   * the fallback content until hydrate() swaps in a canvas. opts.replyColor
   * colours the "@name" of an im4 reply (channels.js passes the sender
   * colour it gives text replies).
   */
  function placeholderHtml(text, escapeHtml, opts) {
    var color = opts && opts.replyColor ? ' data-mco-reply-color="' + escapeHtml(String(opts.replyColor)) + '"' : '';
    return '<span class="mco-image" data-mco-state="pending"' + color + '>' + escapeHtml(text) + '</span>';
  }

  function captionLabel(captions) {
    var text = captions.join('; ');
    return text.length > ARIA_CAPTION_MAX ? text.slice(0, ARIA_CAPTION_MAX) + '…' : text;
  }

  function titleText(description, original) {
    var raw = original.length > TITLE_TEXT_MAX ? original.slice(0, TITLE_TEXT_MAX) + '…' : original;
    return description + '\n' + raw;
  }

  var rawIds = 0;

  // A "Text" button that shows and hides the message's original text, set
  // as textContent in a <code> element, so it can be read and copied.
  function appendOriginalText(el, original, doc) {
    var id = 'mco-image-raw-' + (++rawIds);
    var button = doc.createElement('button');
    button.type = 'button';
    button.className = 'mco-image-text-toggle';
    button.textContent = 'Text';
    button.setAttribute('aria-expanded', 'false');
    button.setAttribute('aria-controls', id);
    button.setAttribute('aria-label', 'Show the original message text');
    var raw = doc.createElement('code');
    raw.className = 'mco-image-raw';
    raw.id = id;
    raw.hidden = true;
    raw.textContent = original;
    if (typeof button.addEventListener === 'function') {
      button.addEventListener('click', function (ev) {
        if (ev && typeof ev.stopPropagation === 'function') ev.stopPropagation();
        raw.hidden = !raw.hidden;
        button.setAttribute('aria-expanded', raw.hidden ? 'false' : 'true');
        button.setAttribute('aria-label', (raw.hidden ? 'Show' : 'Hide') + ' the original message text');
      });
    }
    el.appendChild(button);
    el.appendChild(raw);
  }

  // A note in place of an image that cannot be drawn, original text kept.
  function showNote(el, label, original, doc) {
    var note = doc.createElement('span');
    note.className = 'mco-image-note';
    note.textContent = label;
    el.textContent = '';
    el.title = titleText(label, original);
    el.appendChild(note);
    appendOriginalText(el, original, doc);
  }

  // "@name" before an im4 reply drawing, as channels.js shows a text reply.
  function appendReplyTarget(el, name, doc) {
    var span = doc.createElement('span');
    span.className = 'ch-reply-target mco-image-reply';
    span.textContent = '@' + name;
    var color = typeof el.getAttribute === 'function' ? el.getAttribute('data-mco-reply-color') : null;
    if (color) span.style.color = color;
    el.appendChild(span);
  }

  // im4: vectors drawn at device resolution, fitted to the display size.
  function paintV4(el, decoded, doc, win, mm) {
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
    var reply = decoded.targetName ? ', reply to ' + decoded.targetName : '';
    canvas.setAttribute('aria-label', 'Drawing, ' + w + ' by ' + h + reply +
      (hasText ? ', text: ' + captionLabel(decoded.captions) : ''));
    var original = el.textContent;
    el.textContent = '';
    if (decoded.targetName) appendReplyTarget(el, decoded.targetName, doc);
    el.appendChild(canvas);       // attached first: the font comes from the page
    try {
      var style = win && win.getComputedStyle ? win.getComputedStyle(canvas) : null;
      mm.paintMcoImageV4(ctx, decoded.document, {
        pixelWidth: canvas.width,
        pixelHeight: canvas.height,
        fontFamily: (style && style.fontFamily) || 'sans-serif',
      });
    } catch (e) {
      logFailure('im4', failureClass(e, mm), e);
      el.textContent = original;  // caller shows the damaged-image note
      return false;
    }
    el.title = titleText('im4 drawing, ' + w + '×' + h + reply, original);
    appendOriginalText(el, original, doc);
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
    var original = el.textContent;
    el.title = titleText(decoded.format + ' image, ' + decoded.width + '×' + decoded.height, original);
    el.textContent = '';
    el.appendChild(canvas);
    appendOriginalText(el, original, doc);
    return true;
  }

  /**
   * Replace every pending .mco-image under `container` with its drawing.
   * Decoding waits for the codecs. An image that fails to decode shows
   * "Damaged image", a revision without a decoder "Unsupported image
   * format (imN)", each with its original text one click away; if a codec
   * cannot be loaded, the text stays as it is. Resolves with the number of
   * images drawn. States: drawn, damaged, unsupported, failed (no codec).
   */
  function hydrate(container, deps) {
    deps = deps || {};
    var doc = deps.document || root.document;
    var win = deps.window || root;
    if (!container) return Promise.resolve(0);
    var pending = container.querySelectorAll('.mco-image[data-mco-state="pending"]');
    if (!pending.length) return Promise.resolve(0);
    // Load only the codecs the pending images need.
    var needMeshMonitor = false, needLegacy = false;
    for (var j = 0; j < pending.length; j++) {
      var hit = detect(pending[j].textContent);
      if (!hit || !hit.supported) continue;
      if (hit.format === 'im') needLegacy = true; else needMeshMonitor = true;
    }
    var loadLegacy = deps.loadCodecs || loadCodecs;
    var loadMM = deps.loadMeshMonitorCodec || loadMeshMonitorCodec;
    return Promise.all([
      needLegacy ? loadLegacy(doc) : null,
      needMeshMonitor ? loadMM(doc) : null,
    ]).then(function (loaded) {
      var codecs = Object.assign({}, loaded[0] || {}, loaded[1] || {});
      var drawn = 0;
      for (var i = 0; i < pending.length; i++) {
        var el = pending[i];
        if (!el.isConnected) continue;      // re-rendered while loading
        var original = el.textContent;
        var found = detect(original);
        var state;
        if (!found) {
          state = 'failed';
        } else if (!found.supported) {
          showNote(el, LABEL_UNSUPPORTED + ' (' + found.format + ')', found.text, doc);
          state = 'unsupported';
        } else if (!hasCodec(found, codecs)) {
          state = 'failed';                 // codec unavailable: keep the text
        } else {
          var decoded = decode(original, codecs);
          var ok = false;
          if (decoded) {
            ok = decoded.format === 'im4'
              ? paintV4(el, decoded, doc, win, codecs.MCOImgMeshMonitor)
              : paint(el, decoded, doc);
          }
          if (ok) {
            state = 'drawn';
            drawn++;
          } else {
            showNote(el, LABEL_DAMAGED, found.text, doc);
            state = 'damaged';
          }
        }
        el.setAttribute('data-mco-state', state);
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
    loadMeshMonitorCodec: loadMeshMonitorCodec,
    clearCache: clearCache,
    VENDOR_DIR: MCO_VENDOR_DIR,
    VENDOR_FILES: VENDOR_FILES,
    MM_VENDOR_DIR: MM_VENDOR_DIR,
    MM_VENDOR_FILES: MM_VENDOR_FILES,
    labels: { UNSUPPORTED: LABEL_UNSUPPORTED, DAMAGED: LABEL_DAMAGED },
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
