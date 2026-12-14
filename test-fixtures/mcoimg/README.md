# MCOimg decoder fixtures

Copied unmodified from [HDDen/meshcore-open](https://github.com/HDDen/meshcore-open)
at commit `612357dcb0a488b8d350bae79b43c83d91934832` (MIT licence, copyright (c) 2025 zjs81),
folder `docs/mcoimg-js/tests/`:

- `v3-js-decoder-fixtures.json`: `im3:` messages with their expected pixels
- `v2-js-fixtures.json`: legacy `im:` messages with their expected pixels

Used by `tests/unit/test-mco-image.js`, which runs the v3 fixtures through
MeshMonitor's decoder (`public/vendor/mcoimg-meshmonitor-46a0d4b/`) and
checks its colours against HDDen's palettes. Refresh them together with
`public/vendor/mcoimg-612357d/` when that codec is updated.

Copied unmodified from [Yeraze/meshmonitor](https://github.com/Yeraze/meshmonitor)
at commit `75899c76efe94be6f69bb5076be48c5a83e2c2f4` (unchanged at
`46a0d4b326a105f5ea498d6ea72a8c5f2ea81c63`, the commit the vendored bundle
is built from), folder
`src/utils/mcoImage/__fixtures__/`. They were generated from the Dart
reference codec in HDDen/meshcore-open (tag 9.5.1-mod-1.9.0; MIT licence,
copyright (c) 2025 zjs81), see each file's `_source`:

- `v4-reference-fixtures.json`: the upstream codec tests' `im4:` documents
- `v4-differential-fixtures.json`: randomised `im4:` documents (seed 6586)

Each entry is an `im4:` text and either the decoded document (`dump`, as
`dumpV4` prints it) or the error class it must fail with. Used by
`tests/unit/test-mco-image-v4.js`; refresh them with
`public/vendor/mcoimg-meshmonitor-46a0d4b/`.

`e2e-seed.sql` is CoreScope's own: the `#mcoimg-e2e` channel used by
`tests/e2e/test-mco-image-e2e.js`.
