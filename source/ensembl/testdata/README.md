# Ensembl adapter fixtures

Public metadata only. No reference content is stored here.

## Recorded responses

The official `CHECKSUMS` of the folders of three releases, captured on 2026-12-26 with curl 8.24.0, such as:

```
curl -sS https://ftp.ensembl.org/pub/release-116/gtf/homo_sapiens/CHECKSUMS -o homo_sapiens_116.gtf.CHECKSUMS
curl -sS https://ftp.ensembl.org/pub/release-116/fasta/homo_sapiens/dna/CHECKSUMS -o homo_sapiens_116.dna.CHECKSUMS
curl -sS https://ftp.ensembl.org/pub/release-116/fasta/homo_sapiens/cdna/CHECKSUMS -o homo_sapiens_116.cdna.CHECKSUMS
```

| Files | Release | Why they are here |
|---|---|---|
| `homo_sapiens_116.*` | human, 116 | the last release of this archive, with a genome of the primary assembly |
| `homo_sapiens_75.*` | human, 75 | the last release of GRCh37, still in use: a tab in each line, and the release in the name of every sequence file |
| `drosophila_melanogaster_116.*` | fly, 116 | an assembly with a dot in its name, a genome with only a `toplevel`, and an annotation numbered 63, as Ensembl Genomes counts |

Each line is the output of `sum`: a checksum of 16 bits, the size in blocks of 1024 bytes, and the name.

Each `.CHECKSUMS.meta.json` holds the URL, the accession, the capture date, the tool and the SHA-256 of the body. A recorded file is never edited: tests mutate it in code. The weekly drift job compares them with the live files.
