# x/crypto notice

`golang.org/x/crypto v0.59.0` is linked through the SQLite driver's Adiantum
VFS, which uses its Poly1305 and Argon2 packages. Career Hub's database keys
come from the vault key, not from Argon2. The upstream BSD-style LICENSE and
PATENTS files are retained here.

| File | Upstream SHA-256 |
| --- | --- |
| `LICENSE` | `911f8f5782931320f5b8d1160a76365b83aea6447ee6c04fa6d5591467db9dad` |
| `PATENTS` | `96f408bfae65bf137fc2525d3ecb030271c50c1e90799f87abf8846d8dd505cc` |

Source: [pinned Go x/crypto module](https://github.com/golang/crypto/tree/v0.59.0).
