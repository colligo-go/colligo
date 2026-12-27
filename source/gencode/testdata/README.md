# GENCODE adapter fixtures

Public metadata only. No reference content is stored here.

## Recorded responses

The official `MD5SUMS` of three releases. Those of 44 and M33 are copied from `tools/checksums/`, where they were captured on 2026-10-31 with curl 8.22.0, and were compared with the live files on 2026-12-06 (identical); that of 19 was captured on 2026-12-26 with curl 8.24.0:

```
curl -sS https://ftp.ebi.ac.uk/pub/databases/gencode/Gencode_human/release_19/MD5SUMS -o human_19.MD5SUMS
curl -sS https://ftp.ebi.ac.uk/pub/databases/gencode/Gencode_human/release_44/MD5SUMS -o human_44.MD5SUMS
curl -sS https://ftp.ebi.ac.uk/pub/databases/gencode/Gencode_mouse/release_M33/MD5SUMS -o mouse_M33.MD5SUMS
```

| File | Release | Why it is here |
|---|---|---|
| `human_19.MD5SUMS` | GENCODE 19 | the last release of GRCh37, still in use: its only genome is the one with patches |
| `human_44.MD5SUMS` | GENCODE 44 | the release of `[reference]` in SPEC §14, and the one checked on real files |
| `mouse_M33.MD5SUMS` | GENCODE M33 | a mouse release: another directory, another genome name |

Each `.MD5SUMS.meta.json` holds the URL, the release, the capture date, the tool and the SHA-256 of the body. A recorded file is never edited: tests mutate it in code. The weekly drift job compares them with the live files.

## Synthetic

`malformed.synthetic.MD5SUMS` is written by hand: a line that is not a checksum, a name that leaves the release directory, and the two default files of release 44 (the annotation with a wrong MD5). `html.synthetic.html` has the shape of the page the server answers for a release that does not exist.
