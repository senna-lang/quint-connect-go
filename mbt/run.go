// Package mbt generates Quint traces from Go tests and replays them.
//
// Run is the helper downstream tests call. It invokes the pinned Quint CLI,
// replays the generated ITF plus any configured fixtures through
// quintconnect.Replay, and fails the test on error. FixtureOnly replays saved
// traces and does not require Quint.
package mbt

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/senna-lang/quint-connect-go"
)

const (
	quintVersion = "0.34.0"
	installHint  = "npm install -g @informalsystems/quint@0.34.0"

	defaultSeed       = "1"
	defaultMaxSamples = 10
	defaultMaxSteps   = 20
	defaultTraces     = 1

	traceBasename = "trace_{seq}.itf.json"
)

// Options configures trace generation and replay.
//
// Paths are relative to the test's working directory. Zero Seed, MaxSamples,
// MaxSteps, and Traces mean "1", 10, 20, and 1. Empty Main, Init, and Step
// leave those Quint flags unset so Quint's own defaults apply.
//
// Negative MaxSamples, MaxSteps, or Traces, and a missing Model, are rejected
// only in generation mode. FixtureOnly requires at least one fixture and
// ignores Model, Seed, bounds, Main, Init, Step, and the Quint CLI, including
// its presence and version.
type Options struct {
	// Model is the .qnt path. Required unless FixtureOnly is set.
	Model string

	// Replay is passed to quintconnect.Replay unchanged.
	Replay quintconnect.Config

	// Fixtures are ITF paths replayed after any generated traces, in order.
	// They are read and not modified.
	Fixtures []string

	// FixtureOnly replays Fixtures and does not invoke Quint.
	FixtureOnly bool

	// Seed is the Quint --seed value. Empty means "1".
	Seed string

	// MaxSamples is --max-samples. Zero means 10. Negative is rejected
	// unless FixtureOnly is set.
	MaxSamples int

	// MaxSteps is --max-steps. Zero means 20. Negative is rejected
	// unless FixtureOnly is set.
	MaxSteps int

	// Traces is --n-traces. Zero means 1. Negative is rejected
	// unless FixtureOnly is set.
	Traces int

	// Main, Init, and Step are passed as --main, --init, and --step when
	// nonempty.
	Main string
	Init string
	Step string
}

// Run generates Quint traces and replays them against newDriver.
// It marks itself a helper and fails t on error.
//
// Generation mode requires Quint 0.34.0 on PATH. It runs quint run --mbt into
// a directory from t.TempDir, then replays those traces followed by
// opts.Fixtures in one Replay call. A missing CLI, a version mismatch, a
// generation failure, or zero generated traces fails the test. Saved fixtures
// are not a fallback and are not modified.
func Run(t *testing.T, newDriver func() quintconnect.Driver, opts Options) {
	t.Helper()
	if err := run(t, newDriver, opts); err != nil {
		t.Fatal(err)
	}
}

func run(t *testing.T, newDriver func() quintconnect.Driver, opts Options) error {
	var corpus [][]byte
	if opts.FixtureOnly {
		if len(opts.Fixtures) == 0 {
			return fmt.Errorf("mbt: fixture-only mode requires at least one fixture")
		}
		var err error
		corpus, err = readFiles(opts.Fixtures, "fixture")
		if err != nil {
			return err
		}
	} else {
		norm, err := normalize(opts)
		if err != nil {
			return err
		}
		generated, err := generate(t, norm)
		if err != nil {
			return err
		}
		fixtures, err := readFiles(norm.Fixtures, "fixture")
		if err != nil {
			return err
		}
		corpus = append(generated, fixtures...)
	}
	if err := quintconnect.Replay(corpus, newDriver, opts.Replay); err != nil {
		return fmt.Errorf("mbt: replay: %w", err)
	}
	return nil
}

func normalize(opts Options) (Options, error) {
	if opts.Model == "" {
		return Options{}, fmt.Errorf("mbt: model path is required")
	}
	if opts.MaxSamples < 0 || opts.MaxSteps < 0 || opts.Traces < 0 {
		return Options{}, fmt.Errorf("mbt: negative generation bound (max-samples=%d max-steps=%d traces=%d)", opts.MaxSamples, opts.MaxSteps, opts.Traces)
	}
	if opts.Seed == "" {
		opts.Seed = defaultSeed
	}
	if opts.MaxSamples == 0 {
		opts.MaxSamples = defaultMaxSamples
	}
	if opts.MaxSteps == 0 {
		opts.MaxSteps = defaultMaxSteps
	}
	if opts.Traces == 0 {
		opts.Traces = defaultTraces
	}
	return opts, nil
}

func generate(t *testing.T, opts Options) ([][]byte, error) {
	bin, err := exec.LookPath("quint")
	if err != nil {
		return nil, fmt.Errorf("mbt: quint %s not found: %w; %s", quintVersion, err, installHint)
	}
	ctx := t.Context()
	if err := requireVersion(ctx, bin); err != nil {
		return nil, err
	}
	model, err := filepath.Abs(opts.Model)
	if err != nil {
		return nil, fmt.Errorf("mbt: model path: %w", err)
	}
	dir := t.TempDir()
	args := quintArgs(model, filepath.Join(dir, traceBasename), opts)
	// Dir stays unset. Quint inherits the test working directory, so imports
	// resolved from that directory keep working. The model argument is absolute.
	cmd := exec.CommandContext(ctx, bin, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("mbt: quint run failed: %w\n%s", err, out)
	}
	paths, err := generatedTraces(dir)
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("mbt: quint produced no ITF traces\n%s", out)
	}
	return readFiles(paths, "trace")
}

func requireVersion(ctx context.Context, bin string) error {
	cmd := exec.CommandContext(ctx, bin, "--version")
	out, err := cmd.Output()
	if err != nil {
		detail := ""
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(exit.Stderr) > 0 {
			detail = string(exit.Stderr)
		}
		return fmt.Errorf("mbt: quint --version: %w\n%s\nwant Quint %s; %s", err, strings.TrimSpace(detail), quintVersion, installHint)
	}
	got := strings.TrimSpace(string(out))
	if got != quintVersion {
		return fmt.Errorf("mbt: quint version %q, want %s; %s", got, quintVersion, installHint)
	}
	return nil
}

func quintArgs(model, outPattern string, opts Options) []string {
	args := []string{
		"run", model,
		"--mbt",
		"--backend", "rust",
		"--n-threads", "1",
		"--seed", opts.Seed,
		"--max-samples", strconv.Itoa(opts.MaxSamples),
		"--max-steps", strconv.Itoa(opts.MaxSteps),
		"--n-traces", strconv.Itoa(opts.Traces),
		"--verbosity", "0",
		"--out-itf", outPattern,
	}
	if opts.Main != "" {
		args = append(args, "--main", opts.Main)
	}
	if opts.Init != "" {
		args = append(args, "--init", opts.Init)
	}
	if opts.Step != "" {
		args = append(args, "--step", opts.Step)
	}
	return args
}

type namedTrace struct {
	seq  int
	path string
}

func generatedTraces(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("mbt: read trace dir: %w", err)
	}
	found := make([]namedTrace, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		seq, ok := traceSeq(e.Name())
		if !ok {
			continue
		}
		found = append(found, namedTrace{seq: seq, path: filepath.Join(dir, e.Name())})
	}
	sort.Slice(found, func(i, j int) bool {
		if found[i].seq != found[j].seq {
			return found[i].seq < found[j].seq
		}
		return found[i].path < found[j].path
	})
	paths := make([]string, len(found))
	for i, f := range found {
		paths[i] = f.path
	}
	return paths, nil
}

func traceSeq(name string) (int, bool) {
	rest, ok := strings.CutPrefix(name, "trace_")
	if !ok {
		return 0, false
	}
	num, ok := strings.CutSuffix(rest, ".itf.json")
	if !ok || num == "" {
		return 0, false
	}
	for _, c := range num {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(num)
	if err != nil {
		return 0, false
	}
	return n, true
}

func readFiles(paths []string, kind string) ([][]byte, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	out := make([][]byte, len(paths))
	for i, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("mbt: %s %s: %w", kind, path, err)
		}
		out[i] = raw
	}
	return out, nil
}
