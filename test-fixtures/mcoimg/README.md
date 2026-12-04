# MCOimg decoder fixtures

Copied unmodified from [HDDen/meshcore-open](https://github.com/HDDen/meshcore-open)
at commit `612357dcb0a488b8d350bae79b43c83d91934832` (MIT licence, copyright (c) 2025 zjs81),
folder `docs/mcoimg-js/tests/`:

- `v3-js-decoder-fixtures.json`: `im3:` messages with their expected pixels
- `v2-js-fixtures.json`: legacy `im:` messages with their expected pixels

Used by `tests/unit/test-mco-image.js`. Refresh them together with
`public/vendor/mcoimg-*/` when the vendored codecs are updated.
