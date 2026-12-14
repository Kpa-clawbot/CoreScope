# MCOimg codec (vendored)

Browser-global MCOimg decoder for legacy `im:` images, copied unmodified from
[HDDen/meshcore-open](https://github.com/HDDen/meshcore-open) at commit
`612357dcb0a488b8d350bae79b43c83d91934832`, folder `docs/mcoimg-js/`.
MIT licence, see `LICENSE`.

| File | Global | Formats |
|------|--------|---------|
| `mcoimg-codec.global.js` | `window.MCOImg` | `im:` (v0, v1, v2) and its palette tables |

`im3:` and `im4:` are decoded by MeshMonitor's bundle in
`../mcoimg-meshmonitor-46a0d4b/`; upstream's `mcoimg-v3-codec.global.js` is
not vendored, so CoreScope carries one v3 decoder.

SHA-256 (it matches upstream's `docs/mcoimg-js/SHA256SUMS`):

```
207fd9a61e07737da84105e095dd03451f7f6ccf4de2e719dda259bc3466b9c6  mcoimg-codec.global.js
```

`public/mco-image.js` loads it on demand, only when an `im:` image is shown.
To update: copy the file from a newer upstream commit,
rename this folder to the new short hash, update the checksum above and
`MCO_VENDOR_DIR` in `public/mco-image.js`, then run
`node tests/unit/test-mco-image.js`.
