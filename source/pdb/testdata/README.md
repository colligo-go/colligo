# PDB adapter fixtures

Public metadata only. No coordinate is stored here.

## Recorded responses

What the service of the RCSB says of three entries, captured on 2026-12-26 with curl 8.24.0:

```
curl -sS https://data.rcsb.org/rest/v1/core/entry/1CRN -o 1CRN.entry.json
curl -sS https://data.rcsb.org/rest/v1/holdings/status/1HHB -o 1HHB.status.json
curl -sS https://data.rcsb.org/rest/v1/holdings/status/4HHB -o 4HHB.status.json
```

| File | Why it is here |
|---|---|
| `1CRN.entry.json` | the smallest protein of the examples of every program, with the revision that the file of the entry is in |
| `1HHB.status.json` | an entry that the archive took out, and the one that replaced it |
| `4HHB.status.json` | an entry that is in the archive, so there is no word for it |

Each `.meta.json` holds the URL, the accession, the capture date, the tool and the SHA-256 of the body. A recorded file is never edited: tests mutate it in code. The weekly drift job compares what the adapter makes of the first one, and asks about the other two again.
