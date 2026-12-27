package main

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/colligo-go/colligo/internal/enafake"
	"github.com/colligo-go/colligo/internal/mutants"
)

const (
	loneRun  = "SRR0000007"
	loneFile = loneRun + ".fastq.gz"
	address  = "https://ftp.sra.ebi.ac.uk/vol1/fastq/SRR000/" + loneRun + "/" + loneFile

	exitOfTimeout = 124
)

var downloaders = []struct {
	label string
	args  []string
}{
	{"`colligo get`", []string{"", "get", loneRun}},
	{"`wget -c`", []string{"wget", "-q", "-c", address}},
	{"`curl -C -`", []string{"curl", "-sS", "--fail", "-C", "-", "-O", address}},
	{"`prefetch`", []string{"prefetch", "--output-directory", ".", address}},
}

type origin struct {
	mu       sync.Mutex
	data     []byte
	etag     string
	stop     int
	stopped  bool
	refusals int
	sent     atomic.Int64
	answer   func(o *origin, req *http.Request) reply
	swap     func() []byte
}

type reply struct {
	status int
	data   []byte
	etag   string
	resets int
}

func (o *origin) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	o.mu.Lock()
	r := o.answer(o, req)
	o.mu.Unlock()
	if r.status != http.StatusOK {
		w.Header().Set("Retry-After", "1")
		http.Error(w, http.StatusText(r.status), r.status)
		return
	}
	w.Header().Set("ETag", r.etag)
	http.ServeContent(&counted{ResponseWriter: w, sent: &o.sent, resets: r.resets}, req, "", time.Time{}, bytes.NewReader(r.data))
}

func (o *origin) whole() reply {
	return reply{status: http.StatusOK, data: o.data, etag: o.etag}
}

func (o *origin) reachesTheStop(req *http.Request) bool {
	if o.stopped || req.Method != http.MethodGet || firstByte(req) >= o.stop || o.stop > lastByte(req, len(o.data)) {
		return false
	}
	o.stopped = true
	return true
}

func (o *origin) resetOnce(req *http.Request) reply {
	r := o.whole()
	if o.reachesTheStop(req) {
		r.resets = o.stop - firstByte(req)
	}
	return r
}

func firstByte(req *http.Request) int {
	first, _, _ := strings.Cut(strings.TrimPrefix(req.Header.Get("Range"), "bytes="), "-")
	n, _ := strconv.Atoi(first)
	return n
}

func lastByte(req *http.Request, size int) int {
	_, last, _ := strings.Cut(req.Header.Get("Range"), "-")
	if n, err := strconv.Atoi(last); err == nil {
		return n
	}
	return size
}

type counted struct {
	http.ResponseWriter
	sent   *atomic.Int64
	resets int
}

func (c *counted) Write(p []byte) (int, error) {
	if c.resets == 0 || len(p) < c.resets {
		n, err := c.ResponseWriter.Write(p)
		c.sent.Add(int64(n))
		if c.resets > 0 {
			c.resets -= n
		}
		return n, err
	}
	n, _ := c.ResponseWriter.Write(p[:c.resets])
	c.sent.Add(int64(n))
	conn, _, err := http.NewResponseController(c.ResponseWriter).Hijack()
	if err != nil {
		return n, err
	}
	conn.(*tls.Conn).NetConn().(*net.TCPConn).SetLinger(0)
	conn.Close()
	return n, net.ErrClosed
}

var failures = []struct {
	label  string
	onDisk bool
	answer func(o *origin, req *http.Request) reply
}{
	{"The connection is reset in the middle", false, (*origin).resetOnce},
	{"The connection is reset, and the server ignores `Range`", false, func(o *origin, req *http.Request) reply {
		req.Header.Del("Range")
		req.Header.Del("If-Range")
		return o.resetOnce(req)
	}},
	{"The connection is reset, and the source swaps the file", false, func(o *origin, req *http.Request) reply {
		r := o.resetOnce(req)
		if r.resets > 0 {
			o.data, o.etag = o.swap(), `"second"`
		}
		return r
	}},
	{"The answer is short, and nothing says so", false, func(o *origin, req *http.Request) reply {
		r := o.whole()
		if o.reachesTheStop(req) {
			r.data = o.data[:o.stop]
		}
		return r
	}},
	{"The server is busy (429), twice", false, func(o *origin, req *http.Request) reply {
		if req.Method == http.MethodGet && o.refusals < 2 {
			o.refusals++
			return reply{status: http.StatusTooManyRequests}
		}
		return o.whole()
	}},
	{"The disk is full in the middle (`ENOSPC`)", true, func(o *origin, _ *http.Request) reply { return o.whole() }},
}

type smallDisk struct {
	t      *testing.T
	holder int
	dir    string
}

func mountSmallDisk(t *testing.T, dir string, size int) *smallDisk {
	t.Helper()
	cmd := exec.Command("unshare", "-rm", "sh", "-c", `mount -t tmpfs -o size="$1" tmpfs "$2" && echo mounted && exec cat`, "sh", strconv.Itoa(size), dir)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stdin.Close()
		cmd.Wait()
	})
	if said, err := bufio.NewReader(stdout).ReadString('\n'); said != "mounted\n" {
		t.Fatalf("no small disk could be mounted: %q (%v); a user namespace has to be allowed", said, err)
	}
	return &smallDisk{t: t, holder: cmd.Process.Pid, dir: dir}
}

func (d *smallDisk) inside() []string {
	return []string{"nsenter", "-t", strconv.Itoa(d.holder), "-U", "-m", "--preserve-credentials", "--wdns=" + d.dir}
}

func (d *smallDisk) grow(size int) {
	d.t.Helper()
	args := append(d.inside(), "mount", "-o", "remount,size="+strconv.Itoa(size), "tmpfs", d.dir)
	if out, err := exec.Command(args[0], args[1:]...).CombinedOutput(); err != nil {
		d.t.Fatalf("%v: %s", err, out)
	}
}

type download struct {
	word   string
	intact bool
	again  float64
	took   time.Duration
}

func downloaded(t *testing.T, args []string, failure int, data, swapped []byte, stop int) download {
	t.Helper()
	p := settle(t, mutants.World{Publish: func(ena *enafake.Server) {
		ena.AddRun("PRJEB0007", loneRun, "SINGLE", enafake.File{Base: loneFile, Data: data})
	}})
	o := &origin{data: data, etag: `"first"`, stop: stop, answer: failures[failure].answer, swap: func() []byte {
		p.source.Swap(loneRun, loneFile, swapped)
		return swapped
	}}
	p.source.Host("ftp.sra.ebi.ac.uk", o)
	at := p.dir
	home := t.TempDir()
	p.dir = home
	p.equip(nil)
	p.dir = at
	var disk *smallDisk
	if failures[failure].onDisk {
		disk = mountSmallDisk(t, p.dir, stop)
		p.inside = disk.inside()
		at = filepath.Join("/proc", strconv.Itoa(disk.holder), "root", p.dir)
	}
	start := time.Now()
	for times := 1; times <= 5; times++ {
		code, _ := p.run("timeout", append([]string{"60"}, args...)...)
		if code == exitOfTimeout {
			return download{word: "still trying after a minute"}
		}
		if disk != nil {
			disk.grow(4 * len(data))
		}
		if code != 0 {
			continue
		}
		took := time.Since(start)
		got, err := os.ReadFile(filepath.Join(at, loneFile))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, o.data) {
			return download{word: "**damaged**, and exit 0"}
		}
		word := "intact"
		if times > 1 {
			word = fmt.Sprintf("intact, typed %d times", times)
		}
		return download{word: word, intact: true, again: float64(o.sent.Load()-int64(len(o.data))) / (1 << 20), took: took}
	}
	return download{word: "an error every time"}
}

func inWords(all []download) string {
	counts := map[string]int{}
	for _, d := range all {
		counts[d.word]++
	}
	if len(counts) == 1 {
		return all[0].word
	}
	var parts []string
	for _, d := range all {
		if n := counts[d.word]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d of %d %s", n, len(all), d.word))
			counts[d.word] = 0
		}
	}
	return strings.Join(parts, "; ")
}

func inNumbers(all []download) string {
	var again, took []float64
	for _, d := range all {
		if d.intact {
			again, took = append(again, max(d.again, 0)), append(took, d.took.Seconds())
		}
	}
	if len(took) == 0 {
		return "–"
	}
	slices.Sort(again)
	slices.Sort(took)
	return fmt.Sprintf("%.1f MiB, %.1f s", again[len(again)/2], took[len(took)/2])
}

func TestBenchmarkOfTheFailuresOfADownload(t *testing.T) {
	forTheBenchmark(t, "wget", "curl", "prefetch", "timeout", "unshare", "nsenter")
	data, swapped := enafake.Large(t, loneRun, 8), enafake.Large(t, "SRR0000008", 8)
	columns := []string{"What happens"}
	for _, by := range downloaders {
		columns = append(columns, by.label)
	}
	var words, numbers [][]string
	for i, failure := range failures {
		said, measured := []string{failure.label}, []string{failure.label}
		for _, by := range downloaders {
			args := slices.Clone(by.args)
			if args[0] == "" {
				args[0] = binaryPath
			}
			var all []download
			for tenth := 1; tenth < 10; tenth += 2 {
				all = append(all, downloaded(t, args, i, data, swapped, len(data)/10*tenth))
			}
			said, measured = append(said, inWords(all)), append(measured, inNumbers(all))
		}
		words, numbers = append(words, said), append(numbers, measured)
	}
	versioned(t, "downloads", table(columns, words), true)
	versioned(t, "bytes and time of the downloads", table(columns, numbers), false)
}
