# MCOimg codec (vendored)

Browser-global MCOimg decoders, copied unmodified from
[HDDen/meshcore-open](https://github.com/HDDen/meshcore-open) at commit
`612357dcb0a488b8d350bae79b43c83d91934832`, folder `docs/mcoimg-js/`.
MIT licence, see `LICENSE`.

| File | Global | Formats |
|------|--------|---------|
| `mcoimg-codec.global.js` | `window.MCOImg` | `im:` (v0, v1, v2); also the palette tables every version draws with |
| `mcoimg-v3-codec.global.js` | `window.MCOImgV3` | `im3:` |

SHA-256 (they match upstream's `docs/mcoimg-js/SHA256SUMS`):

```
207fd9a61e07737da84105e095dd03451f7f6ccf4de2e719dda259bc3466b9c6  mcoimg-codec.global.js
462e8fec269272ee553b22cc513b008bc2c30b61fe5dc3b06bdcf66ea09c66a1  mcoimg-v3-codec.global.js
```

`public/mco-image.js` loads them on demand, only when a channel shows an
image message. To update: copy both files from a newer upstream commit,
rename this folder to the new short hash, update the checksums above and
`MCO_VENDOR_DIR` in `public/mco-image.js`, then run
`node tests/unit/test-mco-image.js`.
