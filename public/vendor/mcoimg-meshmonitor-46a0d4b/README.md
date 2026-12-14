# MCOimg v3 and v4 decoders (vendored)

Browser-global decoder for MCOimg v3 pictures (`im3:`) and decoder and
painter for MCOimg v4 drawings (`im4:`), from
[Yeraze/meshmonitor](https://github.com/Yeraze/meshmonitor) at commit
`46a0d4b326a105f5ea498d6ea72a8c5f2ea81c63`, folder `src/utils/mcoImage/`.
MeshMonitor's decoders are TypeScript ports of the Dart reference codec in
[HDDen/meshcore-open](https://github.com/HDDen/meshcore-open). A v4 drawing's
raster layers are v3 images, so one bundle decodes both and CoreScope carries
one v3 decoder, not two. The `im:` (v0–v2) decoder and the palette tables
still come from `../mcoimg-612357d/`.

The decoder files are unchanged from commit
`75899c76efe94be6f69bb5076be48c5a83e2c2f4`, which the previous bundle
(`mcoimg-v4-meshmonitor-75899c7/`, v4 only) was built from: built from either
commit with the entry below, the bundle is byte-identical.

Licences:

- `LICENSE`: BSD 3-Clause, Copyright (c) 2025, meshmonitor contributors.
- `LICENSE-meshcore-open`: MIT, Copyright (c) 2025 zjs81. Most of the files
  are ports of HDDen/meshcore-open (tag 9.5.1-mod-1.9.0, commit
  `fe375741226588440e268002b4975349b2e95ffe`) and carry this notice in their
  source; the bundle does not repeat the per-file headers.

| File | Global | Provides |
|------|--------|----------|
| `mcoimg-meshmonitor.global.js` | `window.MCOImgMeshMonitor` | `decodeV3Text`, `v3ToRgba`, `decodeV4Text`, `collectV4Captions`, `paintMcoImageV4`, `dumpV4`, `MCO_V4_DEFAULT_LIMITS`, the `McoImageV4*Error` and `McoImageV3*Error` classes |

The decoders enforce their own limits (v4: 4096 figures, nesting depth 16,
16384 path points, 16 raster layers and 262144 raster pixels, 4096 text code
points) and throw on anything damaged, newer than they know, or over a limit;
`public/mco-image.js` logs the failure class with `console.debug` and shows a
"Damaged image" note with the original text one click away.

## How the file was made

MeshMonitor ships TypeScript modules, so this one file is the unmodified
source bundled once with esbuild (types removed, modules joined, no
minifying). CoreScope itself has no build step: the file is committed as is
and served directly. Entry file (`vendor/entry.ts`, with a checkout of
MeshMonitor in `meshmonitor-src/` next to the `vendor/` folder; esbuild
writes these relative paths into the bundle's comments):

```ts
// CoreScope vendoring entry for MeshMonitor's MCOimg decoders (im3:, im4:).
export { decodeV3Text } from '../meshmonitor-src/src/utils/mcoImage/v3/decoder.js';
export { v3ToRgba } from '../meshmonitor-src/src/utils/mcoImage/v3/rgba.js';
export { decodeV4Text } from '../meshmonitor-src/src/utils/mcoImage/v4/decoder.js';
export { collectV4Captions } from '../meshmonitor-src/src/utils/mcoImage/v4/captions.js';
export { paintMcoImageV4 } from '../meshmonitor-src/src/utils/mcoImage/v4/paint.js';
export { dumpV4 } from '../meshmonitor-src/src/utils/mcoImage/v4/dump.js';
export { MCO_V4_DEFAULT_LIMITS } from '../meshmonitor-src/src/utils/mcoImage/v4/constants.js';
export {
  McoImageV4CodecError,
  McoImageV4InvalidPayloadError,
  McoImageV4UnsupportedFormatError,
  McoImageV4TooLargeError,
} from '../meshmonitor-src/src/utils/mcoImage/v4/errors.js';
export {
  McoImageV3CodecError,
  McoImageV3InvalidPayloadError,
  McoImageV3InvalidInputError,
} from '../meshmonitor-src/src/utils/mcoImage/v3/errors.js';
```

Command, run in `vendor/`:

```
npx --yes esbuild@0.25.0 entry.ts --bundle --format=iife --global-name=MCOImgMeshMonitor \
  --target=es2018 --platform=browser --charset=utf8 --legal-comments=inline \
  --outfile=mcoimg-meshmonitor.global.js
```

SHA-256:

```
e75656424576371c968ebe43975c3c100a6ff7abbee046ffc2903ce49d07204e  mcoimg-meshmonitor.global.js
```

`public/mco-image.js` loads it on demand, only when an `im3:` or `im4:`
message is shown. To update: check out a newer MeshMonitor commit, rerun the
command, rename this folder to the new short hash, update the checksum above
and `MM_VENDOR_DIR` in `public/mco-image.js`, refresh the fixtures in
`test-fixtures/mcoimg/`, then run `node tests/unit/test-mco-image.js` and
`node tests/unit/test-mco-image-v4.js`.
