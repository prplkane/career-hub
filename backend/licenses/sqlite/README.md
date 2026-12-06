# SQLite driver notices

These files are copied byte-for-byte from checksum-verified Go module sources
for the SQLite driver linked into the sidecar and agent binaries. The runtime
dependency pins are recorded in backend/go.mod and go.sum.

- `github.com/ncruces/go-sqlite3 v0.38.2` is the `database/sql` driver
  (MIT License).
- `github.com/ncruces/go-sqlite3-wasm/v6 v6.7.35401` is a Go translation of
  SQLite 3.54.1. Its own code is MIT No Attribution; the translated code keeps
  its original licenses. SQLite and the bundled `ext/misc` extensions are in
  the public domain. The module's separately licensed `parser` package is not
  imported.
- The translation's minimal C library and memory allocator come from the
  `libc-gen` tool in `github.com/ncruces/wasm2go v0.4.22` (MIT License). The
  tool is a build-time dependency of the module, not a Go import of Career Hub,
  but its generated library is part of the translated code.
- `github.com/ncruces/julianday v1.0.0` converts Julian day numbers
  (MIT License).
- `lukechampine.com/adiantum v1.1.1` implements the Adiantum cipher that
  encrypts database pages at rest (MIT License).

`golang.org/x/sys` and `golang.org/x/crypto` notices are kept under
`licenses/golang-x-sys` and `licenses/golang-x-crypto`.
Review the actual target binary's dependency list again before packaging.

## Source file hashes

Sources are relative to the verified module cache. All hashes are SHA256.

| Source | Retained file | SHA256 |
| --- | --- | --- |
| `github.com/ncruces/go-sqlite3@v0.38.2/LICENSE` | `go-sqlite3/LICENSE` | `8929c89a593807bf0c042272adc7301376a661050876bd702ebdd36cd7c55d2b` |
| `github.com/ncruces/go-sqlite3-wasm/v6@v6.7.35401/LICENSE` | `go-sqlite3-wasm/LICENSE` | `13219037ddf63dbbcf174bf59525d602df7a2e30083f63be566715c858fcb19e` |
| `github.com/ncruces/julianday@v1.0.0/LICENSE` | `julianday/LICENSE` | `38ae43959daf953a393a585b2988672cb65a5a541aca0d0be5e72595a0a16883` |
| `lukechampine.com/adiantum@v1.1.1/LICENSE` | `adiantum/LICENSE` | `1bab848afdf73b64a7d332c4a38316f87e7ac8463d40fdb1152db7172c842990` |
| `github.com/ncruces/wasm2go@v0.4.22/LICENSE` | `wasm2go/LICENSE` | `13b7919ffbff20b54d133748a783ade8b3ecb1810144194aad70928070f2c0df` |

Source provenance: [go-sqlite3 v0.38.2](https://github.com/ncruces/go-sqlite3/tree/v0.38.2),
[go-sqlite3-wasm v6.7.35401](https://github.com/ncruces/go-sqlite3-wasm/tree/v6.7.35401),
[julianday v1.0.0](https://github.com/ncruces/julianday/tree/v1.0.0),
[adiantum v1.1.1](https://github.com/lukechampine/adiantum/tree/v1.1.1) and
[wasm2go v0.4.22](https://github.com/ncruces/wasm2go/tree/v0.4.22).
A source hash records exact retained bytes, not legal advice or a
vulnerability review.
