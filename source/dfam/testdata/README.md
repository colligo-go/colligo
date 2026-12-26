# Dfam adapter fixtures

Public metadata only. No reference content is stored here.

## Recorded responses

The MD5 that Dfam publishes beside four files, captured on 2026-12-26 with curl 8.24.0:

```
curl -sS https://www.dfam.org/releases/Dfam_4.0/families/Dfam-RepeatMasker.lib.gz.md5 -o 4.0_Dfam-RepeatMasker.lib.gz.md5
curl -sS https://www.dfam.org/releases/Dfam_4.0/families/RepeatPeps.lib.gz.md5 -o 4.0_RepeatPeps.lib.gz.md5
curl -sS https://www.dfam.org/releases/Dfam_3.8/families/Dfam-RepeatMasker.lib.gz.md5sum -o 3.8_Dfam-RepeatMasker.lib.gz.md5sum
curl -sS https://www.dfam.org/releases/Dfam_3.7/families/Dfam_curatedonly.embl.gz.md5sum -o 3.7_Dfam_curatedonly.embl.gz.md5sum
```

| File | Why it is here |
|---|---|
| `4.0_Dfam-RepeatMasker.lib.gz.md5` | the library of the current release, in a file that ends in `.md5` since 3.9 |
| `4.0_RepeatPeps.lib.gz.md5` | the peptides, published since 3.9 |
| `3.8_Dfam-RepeatMasker.lib.gz.md5sum` | the first release with the library, in a file that ends in `.md5sum` |
| `3.7_Dfam_curatedonly.embl.gz.md5sum` | the curated families in one file, before they were numbered in parts |

Each `.meta.json` holds the URL, the accession, the capture date, the tool and the SHA-256 of the body. A recorded file is never edited: tests mutate it in code. The weekly drift job compares them with the live files.
