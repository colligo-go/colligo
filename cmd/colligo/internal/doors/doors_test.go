package doors

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestInterruptedChildProcess(t *testing.T) {
	if os.Getenv("COLLIGO_INTERRUPT_CHILD") == "" {
		t.Skip("the child of TestTheSecondInterruptEndsAShutdownThatHangs")
	}
	ctx, stop := Interruptible()
	defer stop()
	fmt.Println("working")
	<-ctx.Done()
	fmt.Println("stopping")
	time.Sleep(time.Minute)
}

func TestTheSecondInterruptEndsAShutdownThatHangs(t *testing.T) {
	child := exec.Command(os.Args[0], "-test.run=^TestInterruptedChildProcess$")
	child.Env = append(os.Environ(), "COLLIGO_INTERRUPT_CHILD=1")
	out, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer child.Process.Kill()
	lines := bufio.NewScanner(out)
	expect := func(want string) {
		t.Helper()
		if !lines.Scan() || lines.Text() != want {
			t.Fatalf("the child said %q, want %q", lines.Text(), want)
		}
	}
	expect("working")
	child.Process.Signal(syscall.SIGINT)
	expect("stopping")
	ended := make(chan error, 1)
	go func() { ended <- child.Wait() }()
	deadline := time.After(20 * time.Second)
	for {
		child.Process.Signal(syscall.SIGINT)
		select {
		case err := <-ended:
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGINT {
				t.Fatalf("the child ended with %v, not by the second interrupt", err)
			}
			return
		case <-deadline:
			t.Fatal("the second interrupt was swallowed")
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func TestFlagsAreReadAfterTheArguments(t *testing.T) {
	flags := flag.NewFlagSet("fetch", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	config, quiet := flags.String("config", "", ""), flags.Bool("quiet", false, "")
	rest, err := Parse(flags, []string{"PRJEB1", "--config", "colligo.toml", "PRJEB2", "--quiet", "--", "--PRJEB3"})
	if err != nil || !slices.Equal(rest, []string{"PRJEB1", "PRJEB2", "--PRJEB3"}) || *config != "colligo.toml" || !*quiet {
		t.Fatalf("arguments %q, config %q, quiet %v (%v)", rest, *config, *quiet, err)
	}
	if _, err := Parse(flags, []string{"PRJEB1", "--unknown"}); err == nil {
		t.Fatal("an unknown flag after an argument was taken for an accession")
	}
}

func TestAnAccessionIsReadAsAPersonGivesIt(t *testing.T) {
	for given, want := range map[string]string{
		"PRJEB12345":   "ena:PRJEB12345",
		" ena:srr123 ": "ena:SRR123",
		"srr123":       "ena:SRR123",
		"ENA:SRR123":   "ena:SRR123",
		"https://www.ebi.ac.uk/ena/browser/view/PRJEB12345": "ena:PRJEB12345",
		"www.ebi.ac.uk/ena/browser/view/PRJEB12345":         "ena:PRJEB12345",
		"ENCSR000AEM":        "encode:ENCSR000AEM",
		" encsr000aem ":      "encode:ENCSR000AEM",
		"ENCFF001RED":        "encode:ENCFF001RED",
		"Encode:ENCSR000AEM": "encode:ENCSR000AEM",
		"www.encodeproject.org/experiments/ENCSR000AEM/": "encode:ENCSR000AEM",
	} {
		ref, err := Accession(given)
		if err != nil || ref.ID+":"+ref.Accession != want {
			t.Errorf("%q gave %+v (%v), want %s", given, ref, err, want)
		}
	}
	for given, says := range map[string]string{
		"": "give the accession", "ena": "give the accession", "ena:": "give the accession", "encode": "give the accession", "ENCODE : ": "give the accession",
		"geo:GSE1":                   `unknown source "geo"; the ones today are ena`,
		"https://example.org/SRR123": "example.org is not an ENA address",
	} {
		if ref, err := Accession(given); err == nil || !strings.Contains(err.Error(), says) || strings.Contains(err.Error(), "--source") {
			t.Errorf("%q was read as %+v (%v)", given, ref, err)
		}
	}
}
