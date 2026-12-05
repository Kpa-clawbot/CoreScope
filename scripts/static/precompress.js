#!/usr/bin/env node
// Adds Brotli (.br) and gzip (.gz) copies beside the text files of a packaged
// tree, for Caddy's `file_server { precompressed br gzip }`. build.sh runs it
// last, after every substitution, so a copy always matches the file it sits
// beside. The originals are never changed.
//
// A copy that would not be smaller is not written: Caddy then serves the
// original (or compresses it on the fly). Output is reproducible: Node's gzip
// writes no file name and a zero mtime. Files are read one at a time, so
// memory stays at about one asset.
//
// Usage: node scripts/static/precompress.js <dir>
'use strict';
const fs = require('fs');
const path = require('path');
const zlib = require('zlib');

const COMPRESSIBLE = new Set(['.css', '.html', '.js', '.json', '.map', '.mjs', '.svg', '.txt', '.xml']);

function* textFiles(dir) {
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) yield* textFiles(full);
    else if (entry.isFile() && COMPRESSIBLE.has(path.extname(entry.name).toLowerCase())) yield full;
  }
}

function encodings(data) {
  return {
    '.br': zlib.brotliCompressSync(data, {
      params: {
        [zlib.constants.BROTLI_PARAM_MODE]: zlib.constants.BROTLI_MODE_TEXT,
        [zlib.constants.BROTLI_PARAM_QUALITY]: zlib.constants.BROTLI_MAX_QUALITY,
        [zlib.constants.BROTLI_PARAM_SIZE_HINT]: data.length,
      },
    }),
    '.gz': zlib.gzipSync(data, { level: zlib.constants.Z_BEST_COMPRESSION }),
  };
}

function precompress(dir) {
  let written = 0;
  for (const file of textFiles(dir)) {
    const data = fs.readFileSync(file);
    for (const [suffix, encoded] of Object.entries(encodings(data))) {
      if (encoded.length >= data.length) continue;
      fs.writeFileSync(file + suffix, encoded);
      written++;
    }
  }
  return written;
}

if (require.main === module) {
  const dir = process.argv[2];
  if (!dir || !fs.statSync(dir, { throwIfNoEntry: false })?.isDirectory()) {
    console.error('usage: node scripts/static/precompress.js <dir>');
    process.exit(2);
  }
  console.log('precompress: ' + precompress(dir) + ' copies in ' + dir);
}

module.exports = { precompress };
