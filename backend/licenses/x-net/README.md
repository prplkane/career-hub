# x/net HTML tokenizer notice

`golang.org/x/net v0.64.0` supplies the HTML tokenizer for email and job-posting
extraction and IDNA/Punycode conversion for the public job-posting resolver. Its
upstream BSD-style LICENSE and PATENTS files are retained here for the future
packaged binary notice set. This does not complete the package-wide license or
security review.

Upgraded from v0.62.0 on 2026-12-17 for
[GO-2026-7051](https://pkg.go.dev/vuln/GO-2026-7051) (IDNA) and
[GO-2026-7052](https://pkg.go.dev/vuln/GO-2026-7052) (HTTP/2). Both fixes are
available in v0.64.0. Go 1.27.5 includes the corresponding standard-library fixes.

Upgraded from v0.61.0 on 2026-11-09 for CVE-2026-78661 (denial of service via
crafted HTML input to `x/net/html`, fixed in v0.62.0). Unlike the earlier
advisory, this one is in the tokenizer itself, which reads untrusted email and
job-posting HTML.

Upgraded from v0.58.0 on 2026-10-13 for CVE-2026-78669 (HTTP/2 SETTINGS
denial of service, fixed in v0.60.0). The tokenizer is not affected, but the
module-level scanner gate is.

`LICENSE` and `PATENTS` are byte-identical across v0.58.0, v0.60.0,
v0.62.0 and v0.64.0.

The retained files were compared against the checksum-verified module source:

| File | Upstream SHA-256 |
| --- | --- |
| `LICENSE` | `911f8f5782931320f5b8d1160a76365b83aea6447ee6c04fa6d5591467db9dad` |
| `PATENTS` | `96f408bfae65bf137fc2525d3ecb030271c50c1e90799f87abf8846d8dd505cc` |

Source: [pinned Go x/net module](https://github.com/golang/net/tree/v0.64.0).
