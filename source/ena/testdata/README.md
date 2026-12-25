# ENA adapter fixtures

Public metadata only. No FASTQ content is stored here.

## Recorded responses

Captured on 2026-12-25 with curl 8.24.0, one request for each file. For a run `ACC`:

```
curl -sS "https://www.ebi.ac.uk/ena/portal/api/filereport?accession=ACC&result=read_run&fields=run_accession,library_layout,fastq_ftp,fastq_md5,fastq_bytes,read_count,base_count,status,experiment_alias,library_strategy,library_source&format=tsv" -o ACC.tsv
```

The report refuses the number of a GEO series or sample. The search takes it as the name under which GEO sent the study or the sample to the SRA, with the same `fields`:

```
curl -sS "https://www.ebi.ac.uk/ena/portal/api/search?result=read_run&query=study_alias%3D%22GSE284072%22&fields=…&format=tsv&limit=0" -o GSE284072.tsv
```

| File | Accession | Why it is here |
|---|---|---|
| `DRR021374.tsv` | DRR021374 | `read_count` is per file |
| `ERR12477684.tsv` | ERR12477684 | `read_count` is the sum of the files |
| `ERR5060520.tsv` | ERR5060520 | labelled `SINGLE`, two files that form a pair |
| `ERR5514981.tsv` | ERR5514981 | three files, `read_count` is the sum |
| `SRR10663037.tsv` | SRR10663037 | pair plus one unpaired file |
| `ERR0000001-not-found.tsv` | ERR0000001 | accession that does not exist: the API answers 200 with the header only |
| `GSE284072.tsv` | GSE284072 | a GEO series: four samples, two of them with two runs, and two kinds of library |
| `GSM8677441.tsv` | GSM8677441 | one sample of that series, with its two runs |
| `GSE47792-not-found.tsv` | GSE47792 | a SuperSeries, which only joins other series: 200 with the header only |

Each `.tsv.meta.json` holds the URL, the accession where the URL has none, the capture date, the tool and the SHA-256 of the body. A recorded file is never edited: tests mutate it in code.

## Synthetic

`html-500.synthetic.html` is written by hand. It has the shape of the HTML 500 page that the API once returned in place of a TSV.
