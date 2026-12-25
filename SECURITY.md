# Security

Colligo handles paths, URLs and credentials of restricted studies. Please report a vulnerability privately, never in a public issue.

## Reporting

Use GitHub's private vulnerability reporting: the "Report a vulnerability" button under the Security tab of this repository. Include the version, what you observed, and how to reproduce it with synthetic data.

Never attach real patient, restricted or controlled-access data to a report, not even a file name.

## Scope

In scope: anything that lets a path, URL or credential of a restricted study leave Colligo (logs, errors, reports, certificates, manifests), and anything that makes Colligo report data as verified when it was not.

## If a key leaks

Take a key that reached a commit, a log or a message as read by others. Deleting it there does not take it back.

1. **Replace it where it was issued, before you look into what happened.** At NCBI, a new key in the settings of the account cancels the old one. At another source, ask whether the old one still works.
2. **If it opens controlled-access data, tell whoever answers for that data at your institution, on the same day.** The deadlines are short: [24 hours](https://web.archive.org/web/20231204155306/https://osp.od.nih.gov/policies/scientific-data-management-policy/categories-statistics-and-summary-information-on-policy-violations/) under the agreement of NIH, and [three business days](https://www.gov.br/anpd/pt-br/canais_atendimento/agente-de-tratamento/comunicado-de-incidente-de-seguranca-cis) in Brazil, to ANPD, when people may be harmed.
3. **Look for where else it is.** Its first ten characters are enough to search with: `git log --all -S<characters>` in every repository of the study, then the logs of the CI, the history of the shell and what you sent to others.
4. **Put the new one in a file that only you can use**, outside the folder of the study, and name that file in `credential_file` (`docs/CONFIDENTIALITY.md` §5.4).

If Colligo wrote the key anywhere, that is a vulnerability of Colligo: report it as above, without the key.
