package mbt

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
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
	// emitITF copies $GOOD_ITF to the --out-itf seq-0 trace.
	emitITF = `out=""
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
	emitGoodITF = versionOK + emitITF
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
	assertInstall(t, err, "0.34.0")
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
	assertInstall(t, err, "0.34.0")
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

func TestQuintVersionOverride(t *testing.T) {
	const version = "0.45.1"
	cases := []struct {
		name   string
		script string
		want   []string
	}{
		{
			name: "exact version",
			script: `#!/bin/sh
if [ "$1" = "--version" ]; then
  printf '%s\n' '` + version + `'
  exit 0
fi
` + emitITF,
		},
		{
			name: "mismatch",
			script: `#!/bin/sh
printf '%s\n' '0.45.1-other'
`,
			want: []string{`quint version "0.45.1-other", want ` + version},
		},
		{
			name: "failed query",
			script: `#!/bin/sh
printf 'version query marker\n' >&2
exit 2
`,
			want: []string{"quint --version:", "version query marker", "want Quint " + version},
		},
		{
			name: "missing CLI",
			want: []string{"quint " + version + " not found"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.script == "" {
				t.Setenv("PATH", t.TempDir())
			} else {
				writeQuint(t, tc.script)
			}
			t.Setenv("GOOD_ITF", writeFixture(t, initZero))
			err := run(t, countCalls(new(int), false), Options{
				Model:        "model.qnt",
				Replay:       observeCount,
				QuintVersion: version,
			})
			if len(tc.want) == 0 {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			assertInstall(t, err, version)
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q missing %q", err, want)
				}
			}
		})
	}
}

func TestCommandFailureDiagnostic(t *testing.T) {
	argvPath := filepath.Join(t.TempDir(), "argv")
	t.Setenv("QUINT_ARGV", argvPath)
	writeQuint(t, versionOK+`pwd > "$QUINT_PWD"
printf '%s\000' "$@" > "$QUINT_ARGV"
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
	_, tail := assertBaseArgs(t, readArgv(t, argvPath), "7", "3", "4", "2")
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
	writeQuint(t, versionOK+`printf '%s\000' "$@" > "$QUINT_ARGV"
printf 'stdout-empty-run\n'
exit 0
`)
	fixture := writeFixture(t, initZero)
	before := mustRead(t, fixture)
	var calls int
	err := run(t, countCalls(&calls, false), Options{
		Model:    "model.qnt",
		Replay:   observeCount,
		Seed:     "7",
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
	_, tail := assertBaseArgs(t, readArgv(t, argvPath), "7", "10", "20", "1")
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
	outputDir := filepath.Join(t.TempDir(), "unused{seq}")
	var calls int
	err = run(t, countCalls(&calls, false), Options{
		FixtureOnly:  true,
		Fixtures:     []string{fixture},
		Model:        "",
		Seed:         "ignored",
		OutputDir:    outputDir,
		QuintVersion: "not-a-version",
		MaxSamples:   -1,
		MaxSteps:     -2,
		Traces:       -3,
		Main:         "ignored",
		Init:         "ignored",
		Step:         "ignored",
		Replay:       observeCount,
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("driver constructed %d times, want 1", calls)
	}
	if _, err := os.Stat(outputDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("fixture-only output directory: Stat(%q) = %v, want not exist", outputDir, err)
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

func TestSeedAndRetainedTraces(t *testing.T) {
	if os.Getenv("QUINT_MBT_TEST_CHILD") == "1" {
		Run(t, countCalls(new(int), false), Options{
			Model:     "model.qnt",
			Replay:    observeCount,
			Seed:      os.Getenv("QUINT_MBT_TEST_SEED"),
			OutputDir: os.Getenv("QUINT_MBT_TEST_OUTPUT_DIR"),
		})
		return
	}

	writeQuint(t, versionOK+`printf '%s\000' "$@" > "$QUINT_ARGV"
`+emitITF)
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	wd := t.TempDir()
	outputDir := filepath.Join("results", "traces\n")
	retained := make(map[string]string)
	cases := []struct {
		name, seed, envSeed, wantSeed, dir, trace string
		wantMismatch                              bool
	}{
		{
			name: "explicit seed and retained mismatch", seed: "0007\n", envSeed: "99", wantSeed: "0007\n",
			dir: outputDir, trace: initOne, wantMismatch: true,
		},
		{
			name: "environment seed and retained success", envSeed: "18446744073709551615", wantSeed: "18446744073709551615",
			dir: outputDir, trace: initZero,
		},
		{
			name: "random seed and temporary output", trace: initZero,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			argvPath := filepath.Join(t.TempDir(), "argv")
			t.Setenv("QUINT_ARGV", argvPath)
			t.Setenv("QUINT_SEED", tc.envSeed)
			t.Setenv("GOOD_ITF", writeFixture(t, tc.trace))
			cmd := exec.CommandContext(t.Context(), bin, "-test.run=^TestSeedAndRetainedTraces$")
			if !tc.wantMismatch {
				cmd.Args = append(cmd.Args, "-test.v")
			}
			cmd.Dir = wd
			cmd.Env = append(cmd.Environ(),
				"QUINT_MBT_TEST_CHILD=1",
				"QUINT_MBT_TEST_SEED="+tc.seed,
				"QUINT_MBT_TEST_OUTPUT_DIR="+tc.dir,
			)
			out, err := cmd.CombinedOutput()
			output := string(out)
			if tc.wantMismatch {
				var exit *exec.ExitError
				if !errors.As(err, &exit) || exit.ExitCode() != 1 ||
					!strings.Contains(output, "mbt: replay: first mismatch at step 0 (trace 0, field count)") {
					t.Fatalf("child did not fail with replay mismatch: %v\n%s", err, output)
				}
			} else if err != nil {
				t.Fatalf("child failed: %v\n%s", err, output)
			}

			args := readArgv(t, argvPath)
			i := slices.IndexFunc(args, func(arg string) bool { return strings.HasPrefix(arg, "--seed=") })
			if i == -1 || slices.Contains(args, "--seed") {
				t.Fatalf("want one --seed=<value> token, got argv %q", args)
			}
			seed := strings.TrimPrefix(args[i], "--seed=")
			if tc.wantSeed != "" {
				if seed != tc.wantSeed {
					t.Errorf("Quint --seed = %q, want %q", seed, tc.wantSeed)
				}
			} else if n, err := strconv.ParseUint(seed, 10, 64); err != nil || strconv.FormatUint(n, 10) != seed {
				t.Errorf("Quint --seed = %q, want unsigned 64-bit decimal", seed)
			}
			if got := runLogValue(t, output, "Quint seed: "); got != seed {
				t.Errorf("logged seed = %q, Quint --seed = %q", got, seed)
			}

			batch := filepath.Dir(quintArg(t, args, "--out-itf"))
			if tc.dir == "" {
				if _, err := os.Stat(batch); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("temporary output: Stat(%q) = %v, want not exist after child exit", batch, err)
				}
				if strings.Contains(output, "mbt: retained ITF directory: ") {
					t.Fatalf("temporary output reported as retained:\n%s", output)
				}
				return
			}
			if got := runLogValue(t, output, "retained ITF directory: "); got != batch {
				t.Errorf("logged batch = %q, Quint output directory = %q", got, batch)
			}
			if !filepath.IsAbs(batch) || filepath.Dir(batch) != filepath.Join(wd, tc.dir) ||
				!strings.HasPrefix(filepath.Base(batch), "quint-mbt-") {
				t.Fatalf("retained batch has unexpected path: %q", batch)
			}
			if _, ok := retained[batch]; ok {
				t.Fatalf("reused retained batch %q", batch)
			}
			retained[batch] = tc.trace
		})
	}
	// The second run must skip the mismatching ITF in the first retained
	// batch, and both batches must still be readable after the children exit.
	for dir, want := range retained {
		if got := string(mustRead(t, filepath.Join(dir, "trace_0.itf.json"))); got != want {
			t.Errorf("retained trace in %q = %s, want %s", dir, got, want)
		}
	}
}

func TestRetainOutputPathFailure(t *testing.T) {
	writeQuint(t, emitGoodITF)
	trace := writeFixture(t, initZero)
	t.Setenv("GOOD_ITF", trace)
	err := run(t, countCalls(new(int), false), Options{
		Model:     "model.qnt",
		Replay:    observeCount,
		OutputDir: trace,
	})
	if err == nil || !strings.Contains(err.Error(), "create output directory") || !strings.Contains(err.Error(), trace) {
		t.Fatalf("err = %v, want output directory error for %q", err, trace)
	}
}

func TestRetainOutputPathReservedMarker(t *testing.T) {
	writeQuint(t, versionOK+"exit 1\n")
	missingParent := filepath.Join(t.TempDir(), "not-created")
	outputDir := filepath.Join(missingParent, "results{seq}", "traces")
	err := run(t, countCalls(new(int), false), Options{
		Model:     "model.qnt",
		Replay:    observeCount,
		OutputDir: outputDir,
	})
	if err == nil || !strings.Contains(err.Error(), `reserved template marker "{seq}"`) ||
		!strings.Contains(err.Error(), strconv.Quote(outputDir)) {
		t.Fatalf("err = %v, want reserved template marker error for %q", err, outputDir)
	}
	if _, err := os.Stat(missingParent); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Stat(%q) = %v, want not exist", missingParent, err)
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

func readArgv(t *testing.T, path string) []string {
	t.Helper()
	text, ok := strings.CutSuffix(string(mustRead(t, path)), "\x00")
	if !ok {
		t.Fatalf("missing final NUL in argv capture %q", path)
	}
	return strings.Split(text, "\x00")
}

func assertInstall(t *testing.T, err error, version string) {
	t.Helper()
	if want := "npm install -g @informalsystems/quint@" + version; err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("error %v missing install hint %q", err, want)
	}
}

func quintArg(t *testing.T, args []string, flag string) string {
	t.Helper()
	i := slices.Index(args, flag)
	if i == -1 || i+1 == len(args) {
		t.Fatalf("missing %s in argv %q", flag, args)
	}
	return args[i+1]
}

func runLogValue(t *testing.T, output, key string) string {
	t.Helper()
	for _, line := range strings.Split(output, "\n") {
		source, value, found := strings.Cut(line, ": mbt: "+key)
		if found {
			if !strings.HasPrefix(strings.TrimSpace(source), "run_test.go:") {
				t.Errorf("log not attributed to the caller of Run: %q", line)
			}
			decoded, err := strconv.Unquote(value)
			if err != nil {
				t.Fatalf("invalid quoted value in log %q: %v", line, err)
			}
			return decoded
		}
	}
	t.Fatalf("missing %q in child output:\n%s", key, output)
	return ""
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
		"--seed=" + seed,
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
