package diagnoses

// Explanation is the long text behind a catalogue entry, written for a reader
// who is not a bioinformatician.
type Explanation struct {
	Means   string
	Why     string
	Do      string
	Confirm string
}

func Explain(id string) (Explanation, bool) {
	e, ok := explanations[id]
	return e, ok
}

var explanations = map[string]Explanation{
	TrailingBlankLines: {
		Means:   "The file is complete, but it ends with one or more empty lines after the last record.",
		Why:     "A script or a copy-and-paste step added newlines at the end. Some tools write a final empty line, and joining files can leave several.",
		Do:      "Nothing is needed for the data. If a program downstream refuses the file, remove the empty lines at the end.",
		Confirm: "Look at the end of the file: 'tail -c 50 file | od -c' for plain text, or 'zcat file.gz | tail -c 50 | od -c' for a .gz file. Newline characters with nothing between them are the empty lines.",
	},
	ReadFailed: {
		Means:   "Colligo could not read the file, so it checked nothing about its content.",
		Why:     "The file could not be opened or read to the end: wrong permissions, a broken symbolic link, an error on the disk or the network drive, or a file removed while the check started.",
		Do:      "Fix the cause (permissions, the path, the drive) and run the check again. Until then, treat the file as unchecked.",
		Confirm: "Try 'head -c 1 file'. If that fails too, the problem is outside Colligo, and the error text in the report says what the system answered.",
	},
	ChangedDuringRead: {
		Means:   "The file changed while Colligo was reading it, so the checksums and counts it computed may describe bytes that were never on the disk together. They are not trusted.",
		Why:     "Another program was still writing to the file, for example a download or a copy in progress, or the file was truncated, renamed or replaced during the check.",
		Do:      "Wait until nothing is writing to the file, then run the check again.",
		Confirm: "Run 'ls -l file' twice a few seconds apart: a size or time that changes means something is still writing it. 'lsof file' lists the programs that have it open.",
	},
	HTMLBody: {
		Means:   "The file is not data: it starts like a web page.",
		Why:     "A download failed and the server answered with an error, login or 'too many requests' page. The downloader saved that page under the name of the data file.",
		Do:      "Delete the file and download it again. If it happens again, open the file in a text editor: the page usually says why, such as a login that is needed, a rate limit or a wrong address.",
		Confirm: "'head -c 300 file' shows text that starts with <html or <!DOCTYPE. This works even for a name ending in .gz, because the page was never compressed.",
	},
	MagicMismatch: {
		Means:   "The first bytes of the file do not match what its name or its declared format says, such as a .gz file that is not gzip.",
		Why:     "The file was renamed, the wrong file was saved under this name, or an error page replaced the data. Now and then an archive itself publishes a plain file under a .gz name.",
		Do:      "Do not use the file as it is. Compare it with what its source publishes: 'colligo check --md5sum <list> <file>' with the MD5 list that came with it, '--expected md5=<checksum>', or '--source <accession>'. If the checksum matches, the source gave the file this name, and Colligo goes on to check its content. If it does not, download the file again.",
		Confirm: "'file name' prints what the file really is. 'head -c 16 file | od -c' shows the first bytes: a gzip file starts with the two bytes 1f 8b.",
	},
	ChecksumMismatch: {
		Means:   "The checksum Colligo computed is not the one that was expected, so these bytes are not the bytes the source published.",
		Why:     "The transfer was cut or corrupted, the file was changed after the download (uncompressed, edited or compressed again), or it is a different file or version.",
		Do:      "Download the file again and compare the checksum before using it. If you changed the file on purpose, compare with the checksum of your changed version instead.",
		Confirm: "Compute it yourself with 'md5sum file' (or 'sha256sum file', or 'sum -r file' for a BSD sum) and compare it with the published value.",
	},
	SizeMismatch: {
		Means:   "The size of the file is not the expected size.",
		Why:     "The transfer stopped early, or the file was replaced, extracted or truncated.",
		Do:      "Resume or repeat the download until the size matches.",
		Confirm: "'stat -c %s file' prints the size in bytes. Compare it with the expected size.",
	},
	StructureInvalid: {
		Means:   "The file is the right kind of file, but its inside is broken: it ends too early or holds damaged records.",
		Why:     "Usually an interrupted download or copy, a disk that filled up while writing, or a compression error. Many tools accept such a file silently and give results that look fine but rest on part of the data.",
		Do:      "Download or copy the file again. Do not analyse the damaged one. A FASTA or a GTF whose last line has no line break fails too, because a file cut in the middle of a line looks the same: if you made the file and know it is whole, add the line break with 'echo >> file.fa'. So does a FASTQ with a read on more than one line, which the format allows: 'seqkit seq file.fastq' writes each read on four. So does a file of the PDB without its END record, or a CIF without the # that ends each of its other categories.",
		Confirm: "For a gzip file, 'gzip -t file.gz' prints an error such as 'unexpected end of file' when it is cut. For FASTQ, the number of lines must be a multiple of 4: 'zcat file.gz | wc -l'.",
	},
	SequenceNameRepeated: {
		Means:   "Two or more sequences of a FASTA have the same name. The name is the text between > and the first space.",
		Why:     "A reference joined with itself, or with another one that holds the same chromosomes, repeats every name. In a FASTA of reads, both mates of a fragment may have been written with the same name.",
		Do:      "Do not use it as a reference. An index looks a sequence up by its name, so a tool keeps one of the copies, counts the reads of one of them, or stops. Use the file its source publishes, or remove or rename the repeated sequences.",
		Confirm: "List the names that repeat: grep '^>' file.fa | cut -d' ' -f1 | sort | uniq -d | head. Colligo compares the first 1,048,576 different names of a file.",
	},
	BGZFEOFMissing: {
		Means:   "The file is BGZF, a gzip made of independent blocks. Every block is whole up to the last byte, but the 28-byte end-of-file block that BGZF writers usually add is missing.",
		Why:     "The end-of-file block is the only mark inside a BGZF file that it ends where its writer meant it to. Without it, a copy that stopped exactly between two blocks still decompresses cleanly, and when the writer closes a block at the end of a read, as some sequencer outputs do, the reads inside look complete too. Some programs never write the block, so its absence alone does not mean the file was cut.",
		Do:      "Compare the file with what its source publishes: 'colligo check --source <accession>' for a public archive, or '--expected md5=<checksum>' or '--expected size=<bytes>' with what the provider sent. A match shows the file is complete. If the source publishes nothing, ask the provider for a checksum.",
		Confirm: "Print the last 28 bytes: 'tail -c 28 file.fastq.gz | od -An -tx1'. With the block they are 1f 8b 08 04 00 00 00 00 00 ff 06 00 42 43 02 00 1b 00 03 00 00 00 00 00 00 00 00 00; anything else means it is missing.",
	},
	FinalNewlineMissing: {
		Means:   "The last line of the file does not end in a line break. The last record is whole: in a FASTQ the last quality line is as long as its sequence, and in any other format a checksum, the declared size or the gzip around it shows that nothing was cut.",
		Why:     "Some programs do not end the last line. A file of another format without the line break and without anything that shows it is whole is reported as structure_invalid instead, because a file cut in the middle of a line looks the same.",
		Do:      "Nothing, to use the file alone. Before joining files with cat, add the line break, or the last line and the first line of the next file become one line.",
		Confirm: "'tail -c 1 file | od -An -c' prints \\n when the line break is there.",
	},
	FormatUnknown: {
		Means:   "Colligo could not tell what kind of data the file holds.",
		Why:     "The file is not FASTQ, FASTA, GTF, CIF or PDB, which are the formats this version understands, or it is empty, or it is damaged at its start.",
		Do:      "If you know the format, say it with --format (fastq, fasta, gtf, cif, pdb, gzip or bgzf). Otherwise check where the file came from.",
		Confirm: "Read the first lines ('head file', or 'zcat file.gz | head'): FASTQ records start with @ and FASTA records start with >.",
	},
	InputPartial: {
		Means:   "The file is a download that has not finished. Colligo writes to a name ending in .part and gives the file its final name only after every check passed.",
		Why:     "The download was interrupted, or it is still running. What arrived is kept, together with a .colligo.json file that says which pieces were verified.",
		Do:      "Run the same colligo get or colligo fetch again: it continues from the last verified piece. Do not rename the file by hand, because nothing says that it is whole.",
		Confirm: "'ls -l' twice, some seconds apart, shows whether the file is still growing.",
	},
	InputSRA: {
		Means:   "The file is an SRA archive, the compact format of the NCBI Sequence Read Archive. It is not a FASTQ file, and Colligo cannot count reads or compare mates inside it.",
		Why:     "The SRA Toolkit command prefetch downloads this archive. The FASTQ files only exist after fasterq-dump or fastq-dump has converted it, and tools that expect FASTQ cannot read it directly.",
		Do:      "Convert it with fasterq-dump, then check the FASTQ files it writes. Add --source ena:<accession> to compare them with what the European Nucleotide Archive declares for the same run.",
		Confirm: "'head -c 8 file' prints NCBI.sra. 'vdb-validate file' from the SRA Toolkit checks the archive itself.",
	},
	InputAlignment: {
		Means:   "The file is a SAM, BAM or CRAM alignment. Colligo recognises it but does not verify it yet, so it is never reported as verified.",
		Why:     "Alignments hold reads placed on a reference genome. Their integrity needs checks that this version does not have, so the honest answer is that nothing was verified.",
		Do:      "Check the FASTQ files the alignment came from. For this file, compare its checksum with the one its source published, and use samtools quickcheck for a quick structural test.",
		Confirm: "'samtools quickcheck file' exits with 0 when the file has a header and ends properly. A BAM is a BGZF file whose content starts with BAM followed by the byte 1; a SAM is text that starts with a line such as @HD or @SQ.",
	},
	InputArchive: {
		Means:   "The file is a ZIP archive. Colligo does not look inside archives, so nothing about the data in it was checked.",
		Why:     "A portal bundled several files into one download, or someone compressed a folder. Spreadsheets saved by Excel or LibreOffice are ZIP archives too, so a samplesheet saved that way ends here as well.",
		Do:      "Extract the archive into a folder, then run colligo check on that folder. If it is a spreadsheet, save it as CSV instead.",
		Confirm: "'unzip -l file' lists what is inside. A ZIP file starts with the two bytes PK.",
	},
	FormatDeclared: {
		Means:   "A flag, a name or a samplesheet says the file is one format, but its content is another.",
		Why:     "The declaration is wrong, or the file is the wrong one.",
		Do:      "Correct the declaration or use the right file.",
		Confirm: "Read the first lines of the file: FASTQ records start with @, FASTA with >, and a GTF has nine columns separated by tabs.",
	},
	CountMismatch: {
		Means:   "The file is well formed, but it holds a different amount of data from what was declared: fewer or more reads or bases.",
		Why:     "A tool may have shortened or trimmed the reads, the file may have been extracted or converted in a way that lost data, or you may hold another version of the data than the one the source describes. Nothing looks broken, which is why only a count catches it.",
		Do:      "Extract or download the file again and compare the counts with the source record. Do not use the data until the difference is explained.",
		Confirm: "Count the reads with 'zcat file.fastq.gz | wc -l' divided by 4. For a run, add up every file of the run; the source record lists its own numbers, for ENA the read_count and base_count fields of the run. Count the bases with: zcat file.fastq.gz | awk 'NR % 4 == 2 { n += length($0) } END { print n }'",
	},
	PairCount: {
		Means:   "The two mate files of a pair (R1 and R2) hold different numbers of reads.",
		Why:     "One file lost reads, for example in a cut transfer or a filter applied to one file only, or the two files do not belong together.",
		Do:      "Do not align these files together. Download both again or fix the pairing. If they are two single-end samples whose names only look like a pair, list them in a samplesheet, one line each, and check it with --samplesheet.",
		Confirm: "Run 'zcat R1.fastq.gz | wc -l' and the same for R2. For a proper pair the two numbers are equal.",
	},
	PairIDs: {
		Means:   "The reads of a pair must appear in the same order in both mate files, but the first or the last read names differ.",
		Why:     "The files come from different samples, or one of them was sorted or filtered on its own.",
		Do:      "Do not align these files together. Check which files belong to the same sample. If they are two single-end samples whose names only look like a pair, list them in a samplesheet, one line each, and check it with --samplesheet.",
		Confirm: "Compare the first read name of each file: 'zcat R1.fastq.gz | head -1' and 'zcat R2.fastq.gz | head -1'. They are the same except for an ending such as /1 and /2.",
	},
	PairOrder: {
		Means:   "The two mate files hold the same number of reads and start and end with the same read, but the read names in between do not come in the same order. Colligo compares a digest of every read name of each mate, taken in the same read as the rest of the check, with the /1 and /2 endings removed.",
		Why:     "An aligner pairs the n-th read of R1 with the n-th read of R2. If one file was reordered, deduplicated or filtered on its own, or a block of reads was swapped, most reads are paired with the wrong mate while the counts and the first and last reads still look right.",
		Do:      "Do not align these files together. Download both again from the source. If the reordering was done on purpose, restore the pairing by read name with a tool made for it before aligning.",
		Confirm: "List the read names of each mate and compare them: diff <(zcat R1.fastq.gz | awk 'NR % 4 == 1 { sub(/\\/[12]$/, \"\", $1); print $1 }') <(zcat R2.fastq.gz | awk 'NR % 4 == 1 { sub(/\\/[12]$/, \"\", $1); print $1 }') | head. The first lines of the output are the first reads out of order.",
	},
	PairSameReads: {
		Means:   "The two mate files agree in read count, read names and order, but they also hold the same sequences, which two ends of one fragment never do. Colligo compares a digest of the first 1,000 sequences of each mate.",
		Why:     "One mate was copied, linked or downloaded in the place of the other, so read 1 is there twice and read 2 is nowhere. The names agree because the mate number is left out of the comparison, and the checksums differ when one copy was compressed again.",
		Do:      "Do not align these files together. Download both mates again and compare each one with the checksum its source published.",
		Confirm: "Compare the first sequences: diff <(zcat R1.fastq.gz | awk 'NR % 4 == 2' | head -1000) <(zcat R2.fastq.gz | awk 'NR % 4 == 2' | head -1000) prints nothing when they are the same.",
	},
	PairSameMate: {
		Means:   "The names end like the two mates of a pair (_1 and _2, or .1 and .2), but every read of both files says it is the same mate, in its name or in its comment. Colligo then does not compare them as a pair.",
		Why:     "Replicates and samples are often numbered _1 and _2, and single-end reads say they are read 1. The other cause is a pair in which the wrong file was saved as one of the mates.",
		Do:      "If they are separate samples, nothing. A samplesheet with one line per sample says so and ends the note. If they should be a pair, find the file whose reads say they are the other mate.",
		Confirm: "'zcat file_2.fastq.gz | head -1' shows the first read: 1:N:0 or /1 is read 1, 2:N:0 or /2 is read 2.",
	},
	PairMissing: {
		Means:   "The name says this file is one mate of a pair (_1, _R1 and so on), but its partner was not among the files checked.",
		Why:     "The partner is in another folder or was left out of the command, or the data is single-end and the name only looks like a mate.",
		Do:      "Add the other mate to the check so Colligo can confirm the pair. If the data is single-end, ignore this note.",
		Confirm: "List the folder with 'ls' and look for the same name with _2 or _R2.",
	},
	MateCollapsed: {
		Means:   "One mate of a pair averages fewer than four bases per read, and less than a twentieth of the length of the other mate, although both files hold the same reads.",
		Why:     "A read 2 cut to one base per read is still a valid FASTQ with the right number of reads and the right names, so the structure and the pair checks pass. It happens when an extraction or a copy shortens the reads. Colligo cannot tell this from a design with a tiny mate, but no design measured by Colligo has a mate under 17 bases on average, and a barcode or index mate is at least 6 to 8.",
		Do:      "Compare with the source: colligo check --source ena:<accession> sums the bases of the run and fails when they differ from what the archive declares. Without a source, extract the file again. If the short mate is by design, ignore this note.",
		Confirm: "Count the bases per read of each mate: zcat R2.fastq.gz | awk 'NR % 4 == 2 { n += length($0); r++ } END { print n / r }'. A value near 1 against a hundred or more for the other mate confirms it.",
	},
	ExtensionMismatch: {
		Means:   "The name of the file suggests one format, but its content is another.",
		Why:     "The file was renamed or saved with a misleading extension.",
		Do:      "Rename the file so the name matches its content. The data itself is not affected.",
		Confirm: "Run 'file name' to see what the content is.",
	},
	SheetRemotePath: {
		Means:   "The samplesheet lists a web or cloud address instead of a local file. Colligo checks local files, so nothing about that entry was checked.",
		Why:     "Some pipelines accept remote data. Colligo does not download anything on its own, so it cannot verify it.",
		Do:      "Download the file, point the samplesheet at the local copy and check again.",
		Confirm: "The report gives the line of the samplesheet. Open the CSV at that line to see the address.",
	},
	SheetSharedFile: {
		Means:   "Two entries of the samplesheet point at files with exactly the same content.",
		Why:     "The same data was listed twice under different names or samples, so a pipeline would count it twice or give two samples identical reads.",
		Do:      "Fix the line that points to the wrong file, or remove the repeated entry.",
		Confirm: "Run 'md5sum' on the files named in the report. Identical checksums mean identical content.",
	},
	SheetDuplicateRow: {
		Means:   "A line of the samplesheet repeats a sample with the same files as another line.",
		Why:     "The line was copied. Lines with the same sample name are meant for different lanes, each with its own files. With the same files, the pipeline merges the data with itself.",
		Do:      "Remove the repeated line, or give it the files of the lane it stands for.",
		Confirm: "Open the samplesheet at the lines named in the report: the sample name and the file columns are identical.",
	},
	SheetMatesSwapped: {
		Means:   "The second-mate files of two samplesheet lines look exchanged: each one fits the first-mate file of the other line.",
		Why:     "The columns of the sheet were edited or sorted separately, so the mates ended up with the wrong sample.",
		Do:      "Exchange the fastq_2 values of the two lines named in the report.",
		Confirm: "Compare the first read names of the fastq_1 and fastq_2 files of each line with 'zcat file | head -1'. The names of a pair match.",
	},
	LockMismatch: {
		Means:   "The analysis was pinned to certain files, byte by byte, and this file is not the one that was pinned.",
		Why:     "Someone replaced it (a newer release of the annotation saved under the same name is the usual case), a program rewrote it, or the disk damaged it.",
		Do:      "If nobody meant to change it, bring the pinned file back and check again. If the change is wanted, run colligo lock again, look at the difference between the two locks, and commit the new one with the analysis that uses it.",
		Confirm: "'b3sum file' prints the same digest colligo shows. In the history of the analysis, 'git log -p colligo.lock' says when the pinned file was chosen and by whom.",
	},
	LockFieldMismatch: {
		Means:   "The file is the pinned one, byte for byte, but the lock describes it wrongly: a release, a count or a format that its content does not have.",
		Why:     "The lock was edited by hand, a merge of two branches took parts of one line from each side, or a version of colligo that reads this format in another way wrote it.",
		Do:      "The data needs nothing. Write the lock again with colligo lock and commit it, so that what it says about the file is true.",
		Confirm: "Run 'colligo check' or 'colligo identify' on the file and compare what they say with its line in colligo.lock.",
	},
	SourceStatus: {
		Means:   "The archive says the run is not public: it is suppressed, withdrawn or restricted, or, at ENCODE, revoked. The files on your disk are unchanged, but the archive no longer stands behind them.",
		Why:     "Archives suppress runs when the data is found to be wrong or is withdrawn by whoever submitted it. Nothing on your disk changes when that happens, so only a comparison with the source shows it.",
		Do:      "Read the archive record of the run to learn why, and do not use the data until you know.",
		Confirm: "Open the run on the archive website and read its status. For ENA the address is https://www.ebi.ac.uk/ena/browser/view/ followed by the accession. When the ENA shows no such run, its status comes from the list of runs that the NCBI publishes. For ENCODE it is https://www.encodeproject.org/files/ followed by the number of the file, and a revoked file is one that ENCODE found to be wrong, or far below its standards, after the release.",
	},
	SourceArchived: {
		Means:   "The source keeps the files of this run and no longer recommends them. At ENCODE an archived file is one that is superfluous or outdated, with nothing wrong in it. The files on your disk are as good as they were.",
		Why:     "The source published newer files, or found that these add nothing to the experiment. When it says which file took the place of this one, the report names it, and that file may be of another experiment.",
		Do:      "Nothing is needed for the data. An analysis that is under way can go on with these files. A new one may take what the source has in their place.",
		Confirm: "Open the file on the website of the source and read its status. For ENCODE the address is https://www.encodeproject.org/files/ followed by the number of the file, which begins with ENCFF.",
	},
	SourceRunReplaced: {
		Means:   "Two runs of the experiment hold the same reads: an older one, which the source archived, and the one that it lists in its place. Either of them is good, and both together are not.",
		Why:     "The source published the same reads again under another number. A study that had the older run gets the newer one beside it at the next download, and a pipeline that takes both counts every read twice, without an error.",
		Do:      "Keep one of the two. In a study, name the other in the configuration, with the reason: left_out = [\"<run>: the same reads as <the other run>\"] in [experiments.<accession>]. Until then fetch downloads nothing more of the experiment.",
		Confirm: "Open the older file on the website of the source: ENCODE names the newer one as the file that supersedes it, and gives both the same library and the same count of reads.",
	},
	SourceRunsSetAside: {
		Means:   "The source lists files under this experiment that are not data for a study, and Colligo leaves them where they are. A run that you already have is not among them: it is judged with the others.",
		Why:     "The source revoked the file, which means that it found it to be wrong, or archived it. Or the file holds what the sequencer rejected, or reads made from the ones of another file, and a study with both would count them twice.",
		Do:      "Nothing is needed. To use one of these files all the same, download it from the website of the source and check it on its own.",
		Confirm: "Open the experiment on the website of the source and compare the status and the type of each FASTQ file with the numbers in the report.",
	},
	SourceAccessionUnlisted: {
		Means:   "The source has no record under this number, so nothing it declares could be compared with the files of that run. An archive that withdraws a run stops listing it, and answers in the same way for a number that never existed. In a study it is blocking: a run that fetch recorded is no longer listed, and the study is incomplete until the source lists it again or its configuration leaves the run out.",
		Why:     "The run was withdrawn, the number was mistyped or belongs to another study, or the archive that keeps the list of withdrawn runs did not answer. The report says which of these Colligo could rule out.",
		Do:      "Check the number. If it is right, run the same command again later, and until then do not take the data as still public. A study that goes on without the run says so in its configuration, with the reason: left_out = [\"<run>: <reason>\"] under [experiments.<accession>].",
		Confirm: "Ask for one run by its own number, with '--source ena:<run>': a run that was withdrawn comes back with its status. A file of ENCODE has its page at https://www.encodeproject.org/files/ followed by its number.",
	},
	SourceFileMissing: {
		Means:   "The source lists a file for this run that is not among the files you checked.",
		Why:     "The file was not downloaded, it is in another folder that you did not name, or it was renamed.",
		Do:      "Download the missing file or add it to the command. The run is incomplete without it.",
		Confirm: "List the folder and look for the name in the report. The source page of the run has its file list.",
	},
	SourceFileUnlisted: {
		Means:   "A file you checked is not one that the source lists for the run.",
		Why:     "It belongs to another run, it was renamed after the download, or it is a second copy of a listed file.",
		Do:      "Check that the file belongs here. If it is a renamed download, restore the name the source uses.",
		Confirm: "Compare the name of the file with the list of files on the source page of the run.",
	},
	SourceFileAmbiguous: {
		Means:   "More than one file you checked stands for the same file of the run, so Colligo could not tell which one to compare with the source and compared none of them.",
		Why:     "The same file name, or the same content, appears in more than one of the folders checked, for example two downloads of the same run.",
		Do:      "Check only one copy: name its folder, or the files themselves.",
		Confirm: "'find . -name <file name>' lists every copy.",
	},
	ReadCountUnexplained: {
		Means:   "The number of reads the source declares for the run matches none of the ways Colligo knows it can be counted. The bases agree, or the MD5 of every file does, so the content is intact.",
		Why:     "The read_count field does not mean the same thing for every run: it can be the reads of each file, of the pairs, or something else. This run uses a meaning Colligo has not seen yet.",
		Do:      "Nothing is needed for the data. Report the accession so that the reading can be added.",
		Confirm: "Count the reads of each file ('zcat file | wc -l', divided by 4) and compare with the declared read_count: per file, as a sum, or counted per pair.",
	},
	LayoutMismatch: {
		Means:   "The archive labels the run as single-end, but its files form a pair. The data is fine; the label is not.",
		Why:     "The library layout recorded at the source is wrong.",
		Do:      "Treat the files as the mates of one sample. A pipeline that trusts the label would treat them as two separate single-end samples.",
		Confirm: "Compare the read names of the two files with 'zcat file | head -4'. Matching names ending in /1 and /2 mean a pair.",
	},
	SourceRowRejected: {
		Means:   "The record of the run at the source was malformed, so Colligo could not use what it declares about that run.",
		Why:     "The archive returned a row with an unreadable or inconsistent field.",
		Do:      "Query the source again later. If the row stays malformed, report it to the archive.",
		Confirm: "Open the run on the archive website and see whether the same field looks wrong there.",
	},
	LibraryMismatch: {
		Means:   "The archive says that the run was made by another method, or from another material, than the type your study gives to the experiment. This compares what the archive declares with your configuration; the reads were not looked at.",
		Why:     "Many studies hold more than one kind of library, such as RNA-seq beside ATAC-seq. A pipeline made for one of them runs on the other without an error, and its numbers look plausible. The type may also be a mistake, or the label at the archive may be.",
		Do:      "Read the record of the run. If the type is wrong, correct it under [experiments.<accession>]. If the run is another kind of library, leave it out, with the reason, in left_out. If it is the label of the archive that is wrong, use type = \"generic\", which compares nothing.",
		Confirm: "Open the run on the archive website and read its library strategy and library source. For ENA the address is https://www.ebi.ac.uk/ena/browser/view/ followed by the accession.",
	},
	BarcodeReadMissing: {
		Means:   "The study says that the experiment was made with a kit of 10x. Such a run has two reads: read 1 names the cell and the molecule, and read 2 is the transcript. The source lists only one of them for this run, so nothing downloaded from it could say which cell a read came from.",
		Why:     "When the run was deposited, one of its reads was marked as technical, or a BAM was given instead of FASTQ files, and the archive made a file only of the read it took for the biological one. The other read is usually still in the file that the NCBI distributes, or in the one deposited.",
		Do:      "Write every read of the run from the file of the NCBI, with 'fasterq-dump --split-files --include-technical <run>', or look for the deposited files at the ENA. Keep them in the study with 'colligo adopt', and leave the run out of the download, with the reason, in left_out. If the experiment was not made with 10x, take chemistry off its section.",
		Confirm: "Open the run on the archive website: it lists one FASTQ file where two are needed. For ENA the address is https://www.ebi.ac.uk/ena/browser/view/ followed by the accession, and the deposited files are in the column submitted_ftp.",
	},
	ChemistryMismatch: {
		Means:   "Read 1 of the run does not fit the kit of 10x that the study declares. Read 1 begins with 16 bases that name the cell, and then with a UMI, which tells the copies of one molecule apart. The UMI has 10 bases in the kits 3' v2 and 5' v1 and v2, and 12 in the later ones. The files are intact; what the study says of them does not hold.",
		Why:     "The text of a study can name the wrong kit, and a study can join runs of two kits. A pipeline that is told the wrong one cuts the UMI in the wrong place and looks for the cells in the wrong list. It ends without an error, and its counts are wrong. Colligo tells the kits apart by the length of read 1, and by where the T that follow the UMI begin.",
		Do:      "Declare the chemistry that the reads show, and give the same one to the pipeline. When the study joins two kits, fetch each sample or run by its own number, each with its own section [experiments.<accession>]. If you are sure of the kit, take chemistry off, and nothing compares it.",
		Confirm: "Look at the bases after the UMI of 10: 'zcat <run>_1.fastq.gz | head -400000 | awk 'NR%4==2' | cut -c27-31 | sort | uniq -c | sort -rn | head'. No bases at all, or many lines that begin with TT, mean a UMI of 10. Two bases of any kind, and then nothing or TTT, mean one of 12.",
	},
	SourceRunFailed: {
		Means:   "This file belongs to a run that failed against the source. The file may be fine on its own, but none of the files of the run can be trusted alone.",
		Why:     "A run is judged as a whole. The failure is in the totals or the status of the run, not in one file.",
		Do:      "Read the report of the run, fix what it names and check again.",
		Confirm: "The issue of the run in the same report says what failed. Run 'colligo explain' with its id for more.",
	},
	SourceFieldEmpty: {
		Means:   "The archive left a field empty for this run, so the comparison that needs it was skipped, not failed.",
		Why:     "Not every archive record is filled in. An empty value means the source declares nothing, which is not the same as declaring zero.",
		Do:      "Nothing is needed for the data. The Not checked list of the report names the comparison that could not be made.",
		Confirm: "Open the run on the archive website and look for the empty field.",
	},
}
