// Package diagnoses is the versioned catalogue that turns a failed
// assertion into a sentence: what was observed, the probable cause and the
// suggested action. An assertion without an entry is a bug.
package diagnoses

import (
	"sort"
	"strings"

	"github.com/colligo-go/colligo/model"
)

const (
	ReadFailed           = "read_failed"
	ChangedDuringRead    = "changed_during_read"
	HTMLBody             = "html_body"
	MagicMismatch        = "magic_mismatch"
	ChecksumMismatch     = "checksum_mismatch"
	SizeMismatch         = "size_mismatch"
	StructureInvalid     = "structure_invalid"
	SequenceNameRepeated = "sequence_name_repeated"
	BGZFEOFMissing       = "bgzf_eof_missing"
	FinalNewlineMissing  = "final_newline_missing"
	FormatUnknown        = "format_unknown"
	FormatDeclared       = "format_declared"
	InputPartial         = "input_partial"
	InputSRA             = "input_sra"
	InputAlignment       = "input_alignment"
	InputArchive         = "input_archive"
	CountMismatch        = "count_mismatch"
	PairCount            = "pair_count"
	PairIDs              = "pair_ids"
	PairOrder            = "pair_order"
	PairSameReads        = "pair_same_reads"
	PairSameMate         = "pair_same_mate"
	PairMissing          = "pair_missing"
	MateCollapsed        = "mate_collapsed"
	ExtensionMismatch    = "extension_mismatch"
	TrailingBlankLines   = "trailing_blank_lines"
	SheetRemotePath      = "sheet_remote_path"
	SheetSharedFile      = "sheet_shared_file"
	SheetDuplicateRow    = "sheet_duplicate_row"
	SheetMatesSwapped    = "sheet_mates_swapped"
	LockMismatch         = "lock_mismatch"
	LockFieldMismatch    = "lock_field_mismatch"

	SourceStatus            = "source_status"
	SourceAccessionUnlisted = "source_accession_unlisted"
	SourceArchived          = "source_archived"
	SourceRunReplaced       = "source_run_replaced"
	SourceRunsSetAside      = "source_runs_set_aside"
	SourceFileMissing       = "source_file_missing"
	SourceFileUnlisted      = "source_file_unlisted"
	SourceFileAmbiguous     = "source_file_ambiguous"
	ReadCountUnexplained    = "read_count_unexplained"
	LayoutMismatch          = "layout_mismatch"
	SourceRowRejected       = "source_row_rejected"
	SourceFieldEmpty        = "source_field_empty"
	SourceRunFailed         = "source_run_failed"
	LibraryMismatch         = "library_mismatch"
	BarcodeReadMissing      = "barcode_read_missing"
	ChemistryMismatch       = "chemistry_mismatch"
)

type Entry struct {
	ID          string
	Mode        string
	Severity    model.Severity
	Observation string
	Cause       string
	Action      string
}

type Values struct {
	Declared string
	Observed string
	Detail   string
}

func (e Entry) Describe(v Values) (observation, cause, action string) {
	r := strings.NewReplacer(
		"{declared}", v.Declared, "{observed}", v.Observed, "{detail}", v.Detail)
	return r.Replace(e.Observation), r.Replace(e.Cause), r.Replace(e.Action)
}

var catalogue = []Entry{
	{
		ID: TrailingBlankLines, Mode: "M4", Severity: model.Advisory,
		Observation: "The file ends with {observed} blank line(s) after the last complete record.",
		Cause:       "A tool that wrote or concatenated the file added empty lines; the records themselves are complete.",
		Action:      "No action is needed for the data; remove the blank lines if a downstream tool rejects them.",
	},
	{
		ID: ReadFailed, Mode: "M10", Severity: model.Fatal,
		Observation: "The file could not be read: {detail}.",
		Cause:       "The disk, the network filesystem or the permissions failed while reading.",
		Action:      "Check the path, the permissions and the health of the storage, then run the check again.",
	},
	{
		ID: ChangedDuringRead, Mode: "M2", Severity: model.Blocking,
		Observation: "The file changed while it was being read; run the check again.",
		Cause:       "Another process wrote to, truncated or replaced the file during the read ({observed}), so the hashes and facts may describe bytes that never existed together.",
		Action:      "Wait until nothing is writing to the file, then run the check again.",
	},
	{
		ID: HTMLBody, Mode: "M3", Severity: model.Fatal,
		Observation: "The file looks like a web page, not data: it starts with HTML.",
		Cause:       "The server answered with an error or login page and the download saved it under the data name.",
		Action:      "Delete the file and download it again; open it in an editor to read the server message if it keeps happening.",
	},
	{
		ID: MagicMismatch, Mode: "M3", Severity: model.Fatal,
		Observation: "The name says {declared}, but the first bytes say {observed}.",
		Cause:       "The file is not what its name or declaration claims, usually an error page or the wrong file saved under that name.",
		Action:      "Do not use the file as it is. Compare it with the checksum its source publishes (--source, --md5sum or --expected md5=…): a match shows that the source gave it this name. Otherwise download it again.",
	},
	{
		ID: ChecksumMismatch, Mode: "M4", Severity: model.Fatal,
		Observation: "The {detail} is {observed}, but {declared} was expected.",
		Cause:       "The bytes on disk differ from the bytes the source published: truncated or corrupted transfer, or a different file.",
		Action:      "Download the file again and compare the checksum before using it.",
	},
	{
		ID: SizeMismatch, Mode: "M4", Severity: model.Fatal,
		Observation: "The file has {observed} bytes, but {declared} bytes were expected.",
		Cause:       "The transfer stopped early or the file was replaced.",
		Action:      "Resume or repeat the download until the size matches.",
	},
	{
		ID: StructureInvalid, Mode: "M4", Severity: model.Blocking,
		Observation: "The {detail} structure is broken: {observed}.",
		Cause:       "The file ends before it should or contains damaged data, as a cut-off download or a failed write does.",
		Action:      "Download the file again; tools downstream may accept it silently and produce plausible but wrong numbers.",
	},
	{
		ID: SequenceNameRepeated, Mode: "M4", Severity: model.Blocking,
		Observation: "More than one sequence of the file is named {observed}.",
		Cause:       "The file was joined with itself or with another one that holds the same sequences, or two different sequences were given one name.",
		Action:      "Do not use it as a reference: a tool that looks a sequence up by name keeps one of them or stops. Use the file its source publishes, or remove or rename the repeated sequence.",
	},
	{
		ID: BGZFEOFMissing, Mode: "M4", Severity: model.Advisory,
		Observation: "The BGZF file has no end-of-file block. Its blocks are whole up to the last byte, so nothing in the file shows a cut, and nothing in it shows that it is complete either.",
		Cause:       "The program that wrote the file did not add the end-of-file block, which the BGZF specification recommends but does not require; some sequencer and demultiplexer outputs leave it out. A copy cut exactly at a block boundary looks the same.",
		Action:      "Compare the file with the checksum or the size its source publishes (--source, or --expected md5=… or size=…): a match shows it is complete.",
	},
	{
		ID: FinalNewlineMissing, Mode: "M4", Severity: model.Advisory,
		Observation: "The last line of the file has no line break. The last record is whole, so no data is missing.",
		Cause:       "The program that wrote the file did not end its last line.",
		Action:      "No action is needed to use this file alone. Add the line break before joining files with cat, or the last line becomes one with the first line of the next file.",
	},
	{
		ID: FormatUnknown, Mode: "M4", Severity: model.Blocking,
		Observation: "The content is not a format Colligo recognises.",
		Cause:       "The file is not FASTQ, FASTA, GTF, CIF or PDB, or it is empty or damaged at the start.",
		Action:      "Declare the format with --format if you know it, or check where the file came from.",
	},
	{
		ID: InputPartial, Mode: "M7", Severity: model.Blocking,
		Observation: "The file is a download that did not finish: its name ends in .part.",
		Cause:       "The download was interrupted or is still running. What arrived is kept so that the download can continue from it.",
		Action:      "Run the same colligo get or colligo fetch again to finish it, then check the file it leaves under the final name.",
	},
	{
		ID: InputSRA, Mode: "M3", Severity: model.Blocking,
		Observation: "The file is an SRA archive (it starts with NCBI.sra), not FASTQ, so nothing about the reads was checked.",
		Cause:       "The SRA Toolkit downloads reads in this compact archive; the FASTQ files exist only after a conversion.",
		Action:      "Convert it with fasterq-dump, then check the FASTQ files it writes with --source ena:<accession> to compare them with the archive.",
	},
	{
		ID: InputAlignment, Mode: "M3", Severity: model.Blocking,
		Observation: "The file is a {observed} alignment, which Colligo does not check yet, so it is not called verified.",
		Cause:       "SAM, BAM and CRAM files hold reads already aligned to a reference; their structure is not verified in this version.",
		Action:      "Check the FASTQ files the alignment came from, and compare this file with the checksum its source published (md5sum or sha256sum).",
	},
	{
		ID: InputArchive, Mode: "M3", Severity: model.Blocking,
		Observation: "The file is a ZIP archive, not data, so nothing about its content was checked.",
		Cause:       "A portal bundled the download, or the files were compressed together; spreadsheets and office documents are ZIP archives too.",
		Action:      "Extract the archive into a folder, then run colligo check on that folder.",
	},
	{
		ID: FormatDeclared, Mode: "M4", Severity: model.Blocking,
		Observation: "The format was declared as {declared}, but the content is {observed}.",
		Cause:       "The declaration or the file name does not match what is inside the file.",
		Action:      "Correct the declaration or use the right file.",
	},
	{
		ID: CountMismatch, Mode: "M15", Severity: model.Blocking,
		Observation: "The content has {observed} {detail}, but {declared} were expected.",
		Cause:       "The content is valid but shorter or longer than the source declared, as with an extraction that shortened the reads.",
		Action:      "Extract or download the file again and compare the counts with the source record.",
	},
	{
		ID: PairCount, Mode: "M5", Severity: model.Blocking,
		Observation: "The mates have a different number of reads: {declared} against {observed}.",
		Cause:       "One of the two files lost reads, or they come from different samples paired by mistake.",
		Action:      "Do not align these files together. Download both again or fix the pairing.",
	},
	{
		ID: PairIDs, Mode: "M5", Severity: model.Blocking,
		Observation: "The mates do not start or end with the same read: {declared} against {observed}.",
		Cause:       "The files come from different samples or were sorted or filtered differently.",
		Action:      "Do not align these files together. Check which files belong to the same sample.",
	},
	{
		ID: PairOrder, Mode: "M5", Severity: model.Blocking,
		Observation: "The mates have the same number of reads and the same first and last read, but the read names in between come in a different order (digest of the read names {declared} against {observed}).",
		Cause:       "One mate was reordered on its own, by a sort or a tool that rewrote each file separately, or reads were swapped in the middle of one file, so many reads sit next to the wrong mate.",
		Action:      "Do not align these files together. Download both again, or restore the pairing by read name before aligning.",
	},
	{
		ID: PairSameReads, Mode: "M5", Severity: model.Blocking,
		Observation: "The two mates hold the same reads: the first {detail} sequences are identical in both files.",
		Cause:       "One mate was copied or downloaded in the place of the other, so one end of every fragment is there twice and the other end is missing.",
		Action:      "Do not align these files together. Download both again and compare each one with the checksum its source published.",
	},
	{
		ID: PairSameMate, Mode: "M5", Severity: model.Advisory,
		Observation: "The names suggest a pair, but the reads of both files say they are mate {observed}, so the files were not compared as a pair.",
		Cause:       "They are two single-end samples, such as replicates numbered _1 and _2, or the wrong file was saved as one of the mates.",
		Action:      "If they are separate samples, no action is needed. If they should be a pair, find the file with the other mate.",
	},
	{
		ID: PairMissing, Mode: "M5", Severity: model.Advisory,
		Observation: "The name says this file is one mate of a pair, but its other mate {declared} is not among the files checked.",
		Cause:       "The other mate was left out of the command or is in another directory, or the data is single-end and the name carries a mate suffix.",
		Action:      "Add the other mate to the same run so the pair can be confirmed; if the data is single-end, no action is needed.",
	},
	{
		ID: MateCollapsed, Mode: "M15", Severity: model.Advisory,
		Observation: "This mate averages {observed}, while its other mate averages {declared}: one mate is almost empty.",
		Cause:       "A mate cut to one or two bases keeps the right number of reads and a valid structure, as when an extraction or a transfer shortens the reads. A few designs do use a very short mate, a barcode or an index, but not one under four bases.",
		Action:      "Compare the bases with the source (check --source ena:<accession>) or extract the file again. If the short mate is by design, no action is needed.",
	},
	{
		ID: ExtensionMismatch, Mode: "M4", Severity: model.Advisory,
		Observation: "The name suggests {declared}, but the content is {observed}.",
		Cause:       "The file was renamed or saved with a misleading extension.",
		Action:      "Rename the file so the name matches its content.",
	},
	{
		ID: SheetRemotePath, Mode: "M6", Severity: model.Blocking,
		Observation: "Samplesheet line {detail} points to a remote location ({observed}), which this version does not check.",
		Cause:       "The samplesheet refers to data by URL, and Colligo checks only local files here; nothing was downloaded and nothing about that entry was verified.",
		Action:      "Download the file and point the samplesheet at the local copy, then check again.",
	},
	{
		ID: SheetSharedFile, Mode: "M19", Severity: model.Blocking,
		Observation: "Samplesheet {detail}: the files listed have identical content (BLAKE3 {declared}).",
		Cause:       "The same data was listed twice under different names or samples, so a pipeline would count it twice or give two samples the same reads.",
		Action:      "Fix the line that points at the wrong file, or remove the repeated entry.",
	},
	{
		ID: SheetDuplicateRow, Mode: "M19", Severity: model.Blocking,
		Observation: "Samplesheet lines {declared} repeat sample {detail} with the same files.",
		Cause:       "A row was copied. Repeated lines of one sample are lanes only when each has different files; with the same files the pipeline merges the reads with themselves.",
		Action:      "Remove the repeated line, or give it the files of the lane it stands for.",
	},
	{
		ID: SheetMatesSwapped, Mode: "M5", Severity: model.Blocking,
		Observation: "The fastq_2 files of samplesheet lines {declared} and {observed} look swapped: each one fits the fastq_1 of the other line.",
		Cause:       "The columns were edited or sorted independently, so the mates of two samples were exchanged.",
		Action:      "Exchange the fastq_2 values of those two lines.",
	},
	{
		ID: LockMismatch, Mode: "M1", Severity: model.Fatal,
		Observation: "The file is not the one colligo.lock pins: it is {observed}, and the lock says {declared}.",
		Cause:       "The file was replaced, edited or damaged after the lock was written; a reference of another release under the same name does this too.",
		Action:      "Bring back the file the lock pins. If the change is meant, run colligo lock again and keep the new lock with the analysis.",
	},
	{
		ID: LockFieldMismatch, Mode: "M1", Severity: model.Blocking,
		Observation: "The bytes are the ones colligo.lock pins, but the lock says {declared} and the content says {observed}.",
		Cause:       "The lock was edited by hand, two versions of it were merged line by line, or another version of colligo wrote it.",
		Action:      "Run colligo lock again on the same files, and read what changed in the lock before keeping it.",
	},
	{
		ID: SourceStatus, Mode: "M16", Severity: model.Blocking,
		Observation: "The source marks run {detail} as {observed}, not {declared}.",
		Cause:       "The archive suppressed, withdrew or restricted the run, usually because the data was found to be wrong. Nothing on the disk changes when that happens, and the source may show the run no more.",
		Action:      "Read the archive record of the run to learn why, and do not use the data until you know.",
	},
	{
		ID: SourceArchived, Mode: "M16", Severity: model.Advisory,
		Observation: "The source marks the files of run {detail} as {observed}.",
		Cause:       "The source has a newer file, run or experiment, or finds this one superfluous. It says nothing against the data.",
		Action:      "No action is needed for the data. A new analysis may take what the source has in its place.",
	},
	{
		ID: SourceRunReplaced, Mode: "M19", Severity: model.Blocking,
		Observation: "The source archived run {observed} and lists {declared} in its place, with the same reads.",
		Cause:       "The source published the same reads again under another number. Nothing is wrong with either run, but the two together count every read twice.",
		Action:      "Keep one of the two. A study names the other in left_out, in [experiments.<accession>].",
	},
	{
		ID: SourceRunsSetAside, Mode: "M6", Severity: model.Advisory,
		Observation: "The source lists runs of {detail} that a study does not take: {observed}.",
		Cause:       "The source revoked or archived them, or they hold reads that the sequencer rejected or that were made from the reads of another run.",
		Action:      "No action is needed. The page of the source shows them too, so it may list more files than Colligo does.",
	},
	{
		ID: SourceAccessionUnlisted, Mode: "M16", Severity: model.Advisory,
		Observation: "The source does not list {detail}: {observed}.",
		Cause:       "The archive withdrew it after the download, or the number is not the one of the data: it was mistyped, or a file belongs to another study.",
		Action:      "Check the number. If it is right, check again later, and until then do not take the data as still public.",
	},
	{
		ID: SourceFileMissing, Mode: "M6", Severity: model.Blocking,
		Observation: "Run {detail} lists {declared}, but no file checked stands for it.",
		Cause:       "The file was not downloaded, was left out of the command, or was renamed.",
		Action:      "Download the missing file or add it to the command; the run is incomplete without it.",
	},
	{
		ID: SourceFileUnlisted, Mode: "M1", Severity: model.Advisory,
		Observation: "The file {observed} is not one the source lists for {declared}.",
		Cause:       "The file belongs to another run, was renamed after download, or is a second copy of a listed file.",
		Action:      "Check that the file belongs here; if it is a renamed download, restore the name the source uses.",
	},
	{
		ID: SourceFileAmbiguous, Mode: "M1", Severity: model.Blocking,
		Observation: "{observed} files stand for {declared} of run {detail}, so none of them was compared with the source.",
		Cause:       "The same file name appears in more than one directory checked, and Colligo cannot tell which copy the run should be judged on.",
		Action:      "Check only one copy, by naming its directory or the files themselves.",
	},
	{
		ID: ReadCountUnexplained, Mode: "M15", Severity: model.Advisory,
		Observation: "Run {detail} declares {declared} reads, which matches no known reading of the files ({observed}).",
		Cause:       "The bases, or the MD5 of every file, agree with the source, so the content is intact; the read_count field of the record means something not yet seen.",
		Action:      "No action is needed for the data. Report the accession so the reading can be added as a fixture.",
	},
	{
		ID: LayoutMismatch, Mode: "M15", Severity: model.Advisory,
		Observation: "Run {detail} is labelled {declared}, but its files form a pair ({observed}).",
		Cause:       "The library layout recorded at the source is wrong; the data itself is intact.",
		Action:      "Treat the files as mates of one sample; a pipeline that trusts the label would treat them as two single-end samples.",
	},
	{
		ID: SourceRowRejected, Mode: "M15", Severity: model.Blocking,
		Observation: "The source record for {detail} could not be used: {observed}.",
		Cause:       "The source returned a malformed row, so what it declares about that run could not be compared with the files.",
		Action:      "Query the source again later; if the row stays malformed, report it to the archive.",
	},
	{
		ID: SourceRunFailed, Mode: "M15", Severity: model.Blocking,
		Observation: "The file belongs to run {detail}, which failed {observed} against the source.",
		Cause:       "The file may be valid on its own, but the run it is part of does not match what the source declares, so none of its files can be trusted alone.",
		Action:      "Read the report of the run, fix what it names, and check again.",
	},
	{
		ID: LibraryMismatch, Mode: "M17", Severity: model.Blocking,
		Observation: "The source calls the library of run {detail} {observed}, but the study declares the type {declared}.",
		Cause:       "The study holds more than one kind of library, the type in its configuration is wrong, or whoever deposited the run gave it the wrong label.",
		Action:      "Correct type in [experiments.<accession>], or leave the run out with left_out. If it is the label at the source that is wrong, the type generic compares nothing.",
	},
	{
		ID: BarcodeReadMissing, Mode: "M17", Severity: model.Blocking,
		Observation: "The chemistry {declared} needs the read with the cell barcodes and the one with the transcript, but for run {detail} the source lists {observed}.",
		Cause:       "The archive made a FASTQ file of only one of the two reads; the other is in the file as it was deposited, or was never deposited.",
		Action:      "Take both reads from the file that the NCBI distributes, or from the one deposited, and keep them with colligo adopt; and leave the run out with left_out. If the study is not of 10x, take chemistry off.",
	},
	{
		ID: ChemistryMismatch, Mode: "M17", Severity: model.Blocking,
		Observation: "The read 1 of run {detail} has {observed}, but the study declares the chemistry {declared}.",
		Cause:       "The chemistry in the configuration is wrong, as the text of a study can be, or the study holds runs of more than one kit.",
		Action:      "Correct chemistry in [experiments.<accession>], and give the same one to the pipeline. A run of another kit is left out with left_out, or fetched by its own number, with a section of its own.",
	},
	{
		ID: SourceFieldEmpty, Mode: "M15", Severity: model.Advisory,
		Observation: "The source record for {detail} is incomplete: {observed}.",
		Cause:       "The archive left a field of the run empty; the comparison that needs it is skipped, not failed.",
		Action:      "No action is needed for the data; the report says which comparison was not made.",
	},
}

// Misdeclared reports whether id says that a run is not what the study declares
// it to be (RELIABILITY.md M17). It is no fault of the files of the run.
func Misdeclared(id string) bool {
	e, _ := Lookup(id)
	return e.Mode == "M17"
}

func Lookup(id string) (Entry, bool) {
	for _, e := range catalogue {
		if e.ID == id {
			return e, true
		}
	}
	return Entry{}, false
}

func IDs() []string {
	ids := make([]string, len(catalogue))
	for i, e := range catalogue {
		ids[i] = e.ID
	}
	sort.Strings(ids)
	return ids
}
