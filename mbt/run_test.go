package mbt

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/senna-lang/quint-connect-go"
)

const (
	initZero = `{"states":[{"count":{"#bigint":"0"},"mbt::actionTaken":"init","mbt::nondetPicks":{}}]}`
	initOne  = `{"states":[{"count":{"#bigint":"1"},"mbt::actionTaken":"init","mbt::nondetPicks":{}}]}`

	versionOK = `#!/bin/sh
if [ "$1" = "--version" ]; then
  printf '%s\n' '0.34.0'
  exit 0
fi
`
	// emitGoodITF is the pinned-version fake Quint: copy $GOOD_ITF to the --out-itf seq-0 trace.
	emitGoodITF = versionOK + `out=""
prev=""
for arg in "$@"; do
  if [ "$prev" = "--out-itf" ]; then
    out=$arg
  fi
  prev=$arg
done
if [ -z "$out" ]; then
  printf 'missing --out-itf\n' >&2
  exit 1
fi
dest=${out%\{seq\}.itf.json}0.itf.json
/bin/cat "$GOOD_ITF" > "$dest"
exit 0
`
)

func TestMissingCLINoFallback(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	fixture := writeFixture(t, initZero)
	var calls int
	err := run(t, countCalls(&calls, false), Options{
		Model:    "model.qnt",
		Replay:   observeCount,
		Fixtures: []string{fixture},
	})
	if err == nil {
		t.Fatal("missing quint succeeded via fixture fallback")
	}
	if !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	assertInstall(t, err)
	if calls != 0 {
		t.Fatalf("driver constructed %d times", calls)
	}
}

func TestVersionMismatch(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "ran")
	t.Setenv("QUINT_LOG", logPath)
	writeQuint(t, `#!/bin/sh
if [ "$1" = "--version" ]; then
  printf '%s\n' '0.33.0'
  exit 0
fi
printf 'ran-generation\n' >> "$QUINT_LOG"
exit 1
`)
	fixture := writeFixture(t, initZero)
	var calls int
	err := run(t, countCalls(&calls, false), Options{
		Model:    "model.qnt",
		Replay:   observeCount,
		Fixtures: []string{fixture},
	})
	if err == nil {
		t.Fatal("version mismatch succeeded via fixture fallback")
	}
	assertInstall(t, err)
	if !strings.Contains(err.Error(), "0.33.0") {
		t.Fatalf("err = %v, want actual version", err)
	}
	if calls != 0 {
		t.Fatalf("driver constructed %d times", calls)
	}
	if _, statErr := os.Stat(logPath); statErr == nil {
		t.Fatal("generation ran despite version mismatch")
	}
}

func TestCommandFailureDiagnostic(t *testing.T) {
	argvPath := filepath.Join(t.TempDir(), "argv")
	t.Setenv("QUINT_ARGV", argvPath)
	writeQuint(t, versionOK+`pwd > "$QUINT_PWD"
printf '%s\n' "$@" > "$QUINT_ARGV"
printf 'marker-QB7 generation failed\n' >&2
exit 2
`)
	pwdPath := filepath.Join(t.TempDir(), "pwd")
	t.Setenv("QUINT_PWD", pwdPath)
	fixture := writeFixture(t, initZero)
	before := mustRead(t, fixture)
	var calls int
	err := run(t, countCalls(&calls, false), Options{
		Model:      "model.qnt",
		Replay:     observeCount,
		Fixtures:   []string{fixture},
		Seed:       "7",
		MaxSamples: 3,
		MaxSteps:   4,
		Traces:     2,
		Main:       "mainmod",
		Init:       "initact",
		Step:       "stepact",
	})
	if err == nil {
		t.Fatal("command failure succeeded via fixture fallback")
	}
	if !strings.Contains(err.Error(), "marker-QB7 generation failed") {
		t.Fatalf("diagnostic missing: %v", err)
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
		t.Fatalf("err = %v, want exit status 2", err)
	}
	if calls != 0 {
		t.Fatalf("driver constructed %d times", calls)
	}
	if !bytes.Equal(before, mustRead(t, fixture)) {
		t.Fatal("fixture modified")
	}
	_, tail := assertBaseArgs(t, readLines(t, argvPath), "7", "3", "4", "2")
	wantTail := []string{"--main", "mainmod", "--init", "initact", "--step", "stepact"}
	if strings.Join(tail, "\x00") != strings.Join(wantTail, "\x00") {
		t.Fatalf("tail = %q, want %q", tail, wantTail)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(mustRead(t, pwdPath))); got != wd {
		t.Fatalf("cwd = %q, want %q", got, wd)
	}
}

func TestNoGeneratedTraces(t *testing.T) {
	argvPath := filepath.Join(t.TempDir(), "argv")
	t.Setenv("QUINT_ARGV", argvPath)
	writeQuint(t, versionOK+`printf '%s\n' "$@" > "$QUINT_ARGV"
printf 'stdout-empty-run\n'
exit 0
`)
	fixture := writeFixture(t, initZero)
	before := mustRead(t, fixture)
	var calls int
	err := run(t, countCalls(&calls, false), Options{
		Model:    "model.qnt",
		Replay:   observeCount,
		Fixtures: []string{fixture},
	})
	if err == nil {
		t.Fatal("zero traces succeeded via fixture fallback")
	}
	msg := err.Error()
	if !strings.Contains(msg, "no ITF traces") || !strings.Contains(msg, "stdout-empty-run") {
		t.Fatalf("err = %v", err)
	}
	if calls != 0 {
		t.Fatalf("driver constructed %d times", calls)
	}
	if !bytes.Equal(before, mustRead(t, fixture)) {
		t.Fatal("fixture modified")
	}
	_, tail := assertBaseArgs(t, readLines(t, argvPath), defaultSeed, "10", "20", "1")
	if len(tail) != 0 {
		t.Fatalf("default run appended %q", tail)
	}
}

func TestFixtureOnlyNoCLI(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	err := run(t, countCalls(new(int), false), Options{
		FixtureOnly: true,
		Replay:      observeCount,
		MaxSamples:  -1,
		MaxSteps:    -2,
		Traces:      -3,
	})
	if err == nil || !strings.Contains(err.Error(), "at least one fixture") {
		t.Fatalf("err = %v, want missing fixture", err)
	}

	fixture := writeFixture(t, initZero)
	var calls int
	err = run(t, countCalls(&calls, false), Options{
		FixtureOnly: true,
		Fixtures:    []string{fixture},
		Model:       "",
		Seed:        "ignored",
		MaxSamples:  -1,
		MaxSteps:    -2,
		Traces:      -3,
		Main:        "ignored",
		Init:        "ignored",
		Step:        "ignored",
		Replay:      observeCount,
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("driver constructed %d times, want 1", calls)
	}
}

func TestFreshReplayMismatch(t *testing.T) {
	good := writeFixture(t, initZero)
	t.Setenv("GOOD_ITF", good)
	writeQuint(t, emitGoodITF)
	var calls int
	err := run(t, countCalls(&calls, true), Options{
		Model:      filepath.Join("..", "conformance", "counter.qnt"),
		Replay:     observeCount,
		Seed:       "1",
		MaxSamples: 1,
		MaxSteps:   2,
		Traces:     1,
	})
	var mismatch *quintconnect.MismatchError
	if !errors.As(err, &mismatch) {
		t.Fatalf("err = %v, want MismatchError", err)
	}
	if mismatch.Trace != 0 || mismatch.Step != 0 || mismatch.Field != "count" {
		t.Fatalf("mismatch = %+v", mismatch)
	}
	if calls != 1 {
		t.Fatalf("driver constructed %d times, want 1", calls)
	}
}

func TestDefaultCatchesFixtureMismatch(t *testing.T) {
	good := writeFixture(t, initZero)
	bad := writeFixture(t, initOne)
	before := mustRead(t, bad)
	t.Setenv("GOOD_ITF", good)
	writeQuint(t, emitGoodITF)
	var calls int
	err := run(t, countCalls(&calls, false), Options{
		Model:      "model.qnt",
		Replay:     observeCount,
		Fixtures:   []string{bad},
		MaxSamples: 1,
		MaxSteps:   1,
		Traces:     1,
	})
	var mismatch *quintconnect.MismatchError
	if !errors.As(err, &mismatch) {
		t.Fatalf("err = %v, want MismatchError", err)
	}
	if mismatch.Trace != 1 || mismatch.Step != 0 || mismatch.Field != "count" {
		t.Fatalf("mismatch = %+v, want fixture trace 1", mismatch)
	}
	if calls != 2 {
		t.Fatalf("driver constructed %d times, want 2", calls)
	}
	if !bytes.Equal(before, mustRead(t, bad)) {
		t.Fatal("fixture modified")
	}
}

func TestRejectsNegativeBoundsAndMissingModel(t *testing.T) {
	cases := []struct {
		name string
		opts Options
		want string
	}{
		{"samples", Options{Model: "model.qnt", MaxSamples: -1}, "negative generation bound"},
		{"steps", Options{Model: "model.qnt", MaxSteps: -1}, "negative generation bound"},
		{"traces", Options{Model: "model.qnt", Traces: -1}, "negative generation bound"},
		{"model", Options{}, "model path is required"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.opts.Replay = observeCount
			err := run(t, countCalls(new(int), false), tc.opts)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestCollectsGeneratedTracesInSeqOrder(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"trace_10.itf.json", "trace_2.itf.json", "trace_0.itf.json", "notes.txt", "trace_{seq}.itf.json"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := generatedTraces(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		filepath.Join(dir, "trace_0.itf.json"),
		filepath.Join(dir, "trace_2.itf.json"),
		filepath.Join(dir, "trace_10.itf.json"),
	}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("got %q, want %q", got, want)
	}
}

var observeCount = quintconnect.Config{Observe: []string{"count"}}

type countDriver struct {
	n      int64
	broken bool
}

func (d *countDriver) Step(action string, picks map[string]quintconnect.Value) error {
	switch action {
	case "init":
		if d.broken {
			d.n = 1
		} else {
			d.n = 0
		}
	case "step":
		n, err := picks["n"].AsInt64()
		if err != nil {
			return err
		}
		d.n += n
	default:
		return errors.New("unknown action " + action)
	}
	return nil
}

func (d *countDriver) Observe() (map[string]quintconnect.Value, error) {
	return map[string]quintconnect.Value{"count": quintconnect.Int64(d.n)}, nil
}

func countCalls(n *int, broken bool) func() quintconnect.Driver {
	return func() quintconnect.Driver {
		*n++
		return &countDriver{broken: broken}
	}
}

func writeQuint(t *testing.T, script string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake quint shell is not portable")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "quint")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
}

func writeFixture(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fixture.itf.json")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	text := strings.TrimSuffix(string(mustRead(t, path)), "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func assertInstall(t *testing.T, err error) {
	t.Helper()
	msg := err.Error()
	if !strings.Contains(msg, quintVersion) || !strings.Contains(msg, installHint) {
		t.Fatalf("error %q missing version or install hint", msg)
	}
}

func assertBaseArgs(t *testing.T, args []string, seed, samples, steps, traces string) (string, []string) {
	t.Helper()
	wantModel, err := filepath.Abs("model.qnt")
	if err != nil {
		t.Fatal(err)
	}
	prefix := []string{
		"run", wantModel,
		"--mbt",
		"--backend", "rust",
		"--n-threads", "1",
		"--seed", seed,
		"--max-samples", samples,
		"--max-steps", steps,
		"--n-traces", traces,
		"--verbosity", "0",
		"--out-itf",
	}
	if len(args) < len(prefix)+1 {
		t.Fatalf("args = %q", args)
	}
	for i, want := range prefix {
		if args[i] != want {
			t.Fatalf("args[%d] = %q, want %q\nfull %q", i, args[i], want, args)
		}
	}
	out := args[len(prefix)]
	if !filepath.IsAbs(out) || filepath.Base(out) != traceBasename {
		t.Fatalf("out-itf = %q", out)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(out) == wd {
		t.Fatalf("output dir is the working directory: %s", out)
	}
	return out, args[len(prefix)+1:]
}
