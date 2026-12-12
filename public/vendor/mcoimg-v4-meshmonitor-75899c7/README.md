# MCOimg v4 decoder (vendored)

Browser-global decoder and painter for MCOimg v4 drawings (`im4:` messages),
from [Yeraze/meshmonitor](https://github.com/Yeraze/meshmonitor) at commit
`75899c76efe94be6f69bb5076be48c5a83e2c2f4`, folder `src/utils/mcoImage/`.
Upstream has no JavaScript v4 decoder of its own yet (only the Dart one in
[HDDen/meshcore-open](https://github.com/HDDen/meshcore-open)); MeshMonitor's
is a TypeScript port of it.

Licences:

- `LICENSE`: BSD 3-Clause, Copyright (c) 2025, meshmonitor contributors.
- `LICENSE-meshcore-open`: MIT, Copyright (c) 2025 zjs81. Most of the files
  are ports of HDDen/meshcore-open (tag 9.5.1-mod-1.9.0, commit
  `fe375741226588440e268002b4975349b2e95ffe`) and carry this notice in their
  source; the bundle does not repeat the per-file headers.

| File | Global | Provides |
|------|--------|----------|
| `mcoimg-v4.global.js` | `window.MCOImgV4` | `decodeV4Text`, `collectV4Captions`, `paintMcoImageV4`, `dumpV4`, `MCO_V4_DEFAULT_LIMITS`, the `McoImageV4*Error` classes and `McoImageV3CodecError` |

The decoder enforces its own complexity limits (4096 figures, nesting depth
16, 16384 path points, 16 raster layers and 262144 raster pixels, 4096 text
code points) and throws on anything damaged, newer than it knows, or over a
limit; `public/mco-image.js` then keeps the message as text.

## How the file was made

MeshMonitor ships TypeScript modules, so this one file is the unmodified
source bundled once with esbuild (types removed, modules joined, no
minifying). CoreScope itself has no build step: the file is committed as is
and served directly. Entry file (`entry.ts`, next to a checkout of
MeshMonitor in `meshmonitor-src/`):

```ts
// CoreScope vendoring entry for MeshMonitor's MCOimg v4 (im4:) decoder.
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
export { McoImageV3CodecError } from '../meshmonitor-src/src/utils/mcoImage/v3/errors.js';
```

Command:

```
npx --yes esbuild@0.25.0 entry.ts --bundle --format=iife --global-name=MCOImgV4 \
  --target=es2018 --platform=browser --charset=utf8 --legal-comments=inline \
  --outfile=mcoimg-v4.global.js
```

SHA-256:

```
94e57b097e404df6d91627488b26e63de77cdcdfb53bc218e38989017d34f0f4  mcoimg-v4.global.js
```

`public/mco-image.js` loads it on demand, only when an `im4:` message is
shown. To update: check out a newer MeshMonitor commit, rerun the command,
rename this folder to the new short hash, update the checksum above and
`V4_VENDOR_DIR` in `public/mco-image.js`, refresh the v4 fixtures in
`test-fixtures/mcoimg/`, then run `node tests/unit/test-mco-image-v4.js`.
