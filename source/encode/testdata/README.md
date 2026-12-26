# ENCODE adapter fixtures

Public metadata only. No FASTQ content is stored here.

## Recorded responses

Captured on 2026-12-25 with curl 8.24.0 and jq 1.8.2, one request for each file: the search that the adapter makes for the experiment (`searchFor` in `encode.go`), whose address is in the `.meta.json`.

```
curl -sS "$url" | jq '{"@graph", total, notification}' > ENCSR000AEM.json
```

The answer also has the filters of the page, with the names of laboratories, which the adapter does not read: `jq` leaves them out before anything is written.

| File | Why it is here |
|---|---|
| `ENCSR000AEM.json` | two pairs, and in each one the second read comes first in the numbers |
| `ENCSR000AIZ.json` | single-ended files, and two revoked second reads that name two of them as their mates |
| `ENCSR000EXI.json` | reads that the sequencer rejected, listed as released |
| `ENCSR176BAH.json` | a wholly revoked experiment |
| `ENCSR332LFL.json` | a wholly archived experiment |
| `ENCSR472SEY.json` | two released pairs, the two archived ones that they superseded, and ten revoked files: eight of 20 bytes, and two that the portal no longer has |
| `ENCSR634LOX.json` | files under controlled access: the portal lists them and has none to give |
| `ENCSR658QEA.json` | a functional characterization experiment, with two files of index reads for a pair, and an archived run beside |
| `ENCSR805DID.json` | filtered reads, made from the other files |
| `ENCSR872ZHM.json` | pairs whose second read is archived and whose first is not |
| `ENCSR874XXM.json` | an experiment whose only FASTQ files are subreads |
| `ENCSR957EIW.json` | a single-cell unit |

Each `.json.meta.json` holds the URL, the capture date, the tools and the SHA-256 of the file. A recorded file is never edited: tests change it in code. For a number that it does not list the portal answers 404, which reaches the adapter as an error without a body, so there is nothing to record.
