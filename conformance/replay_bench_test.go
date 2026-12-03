package conformance

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/senna-lang/quint-connect-go"
)

// Phase 1 measurement of the unmodified raw API, quintconnect.Replay.
// Production code is not involved in this file except as the callee.
//
// Main comparison, predeclared:
//
//	fixture: traces/simulation_0.itf.json (committed quint run --mbt, seed 1)
//	config:  MBT (ActionPath empty, Observe count) — the extract that fixture records
//	scale:   1 trace and 16 traces of those same bytes (not a longer or synthetic trace)
//	drivers: healthy (pass), broken-init (first mismatch step 0),
//	         broken-second-add (first mismatch step 2; "later mismatch")
//	length:  3 states/trace (init, add n=2, add n=2). Locked by TestReplayBenchContract.
//
// traces/named-test_0.itf.json is measured at 1 trace with the act config so both
// committed official fixtures are in the run. It is not part of the 1-vs-16 comparison.
//
// The timed region is the Replay call. Fixture bytes are read once in TestMain.
// The corpus slice is built before the timer. Nothing parses the ITF before Replay.
// Verdict checks run after the timed loop.
//
// DriverOnly is a lower bound: the Step and Observe calls Replay actually makes
// for that outcome, on the real Counter, with the picks Replay passed, and with
// no parse and no compare. Mismatch returns at the first difference, so that
// bound does not grow with corpus size. Healthy does.

const (
	simStates   = 3
	namedStates = 3
	traceScale  = 16
)

var (
	simRaw   []byte
	namedRaw []byte
)

func TestMain(m *testing.M) {
	var err error
	simRaw, err = os.ReadFile(filepath.Join("traces", "simulation_0.itf.json"))
	if err != nil {
		panic(err)
	}
	namedRaw, err = os.ReadFile(filepath.Join("traces", "named-test_0.itf.json"))
	if err != nil {
		panic(err)
	}
	if len(simRaw) == 0 || len(namedRaw) == 0 {
		panic("conformance fixture is empty")
	}
	os.Exit(m.Run())
}

type replayCase struct {
	name     string
	traces   int
	mode     Mode
	wantStep int // -1 is pass
}

func BenchmarkReplaySim(b *testing.B) {
	cases := [...]replayCase{
		{"healthy/1", 1, Healthy, -1},
		{"healthy/16", traceScale, Healthy, -1},
		{"broken-init/1", 1, BrokenInit, 0},
		{"broken-init/16", traceScale, BrokenInit, 0},
		{"later-mismatch/1", 1, BrokenSecondAdd, 2},
		{"later-mismatch/16", traceScale, BrokenSecondAdd, 2},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			benchReplay(b, simRaw, tc, true, simStates)
		})
	}
}

func BenchmarkReplayNamed(b *testing.B) {
	cases := [...]replayCase{
		{"healthy/1", 1, Healthy, -1},
		{"broken-init/1", 1, BrokenInit, 0},
		{"later-mismatch/1", 1, BrokenSecondAdd, 2},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			benchReplay(b, namedRaw, tc, false, namedStates)
		})
	}
}

func benchReplay(b *testing.B, raw []byte, tc replayCase, mbt bool, states int) {
	b.Helper()
	corpus := repeatRaw(raw, tc.traces)
	cfg := Config(mbt)
	newDriver := func() quintconnect.Driver { return New(tc.mode, mbt) }
	b.SetBytes(int64(len(raw)) * int64(tc.traces))

	var err error
	for b.Loop() {
		err = quintconnect.Replay(corpus, newDriver, cfg)
	}
	// Loop's first call ResetTimer, which drops metrics reported before it.
	b.ReportMetric(float64(tc.traces), "traces/op")
	b.ReportMetric(float64(states), "states/trace")
	b.ReportMetric(float64(drivenSteps(tc, states)), "driven-steps/op")
	checkVerdict(b, err, tc.wantStep)
}

// drivenSteps is the number of Step calls Replay makes. Identical traces fail
// on trace 0, so a mismatch does not scale with corpus size. Healthy does.
func drivenSteps(tc replayCase, states int) int {
	if tc.wantStep < 0 {
		return tc.traces * states
	}
	return tc.wantStep + 1
}

// BenchmarkDriverOnlySim times the Counter callbacks Replay actually issues.
// broken-init and later-mismatch stop on trace 0, so one bench bounds both
// corpus sizes. healthy/16 constructs 16 drivers.
func BenchmarkDriverOnlySim(b *testing.B) {
	cases := [...]replayCase{
		{"healthy/1", 1, Healthy, -1},
		{"healthy/16", traceScale, Healthy, -1},
		{"broken-init", 1, BrokenInit, 0},
		{"later-mismatch", 1, BrokenSecondAdd, 2},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			benchDriverOnly(b, simRaw, tc, true)
		})
	}
}

func benchDriverOnly(b *testing.B, raw []byte, tc replayCase, mbt bool) {
	b.Helper()
	tapes, err := recordReplay(raw, tc.traces, tc.mode, mbt)
	checkVerdict(b, err, tc.wantStep)
	if len(tapes) == 0 || len(tapes[0].calls) == 0 {
		b.Fatal("driver was not called")
	}
	steps := 0
	for _, tape := range tapes {
		steps += len(tape.calls)
	}

	var obs map[string]quintconnect.Value
	for b.Loop() {
		obs, err = driveRecorded(tapes, tc.mode, mbt)
	}
	b.ReportMetric(float64(len(tapes)), "drivers/op")
	b.ReportMetric(float64(steps), "driver-steps/op")
	if err != nil {
		b.Fatal(err)
	}
	if _, ok := obs["count"]; !ok {
		b.Fatal("driver returned no count")
	}
}

func TestReplayBenchContract(t *testing.T) {
	if !bytes.Contains(simRaw, []byte(`"mbt::actionTaken"`)) {
		t.Fatal("simulation fixture is not the committed MBT trace")
	}
	if bytes.Contains(namedRaw, []byte(`"mbt::actionTaken"`)) {
		t.Fatal("named fixture unexpectedly has mbt fields")
	}

	t.Run("sim/mbt", func(t *testing.T) {
		checkFixture(t, simRaw, true, simStates, "init", "step")
	})
	t.Run("named/act", func(t *testing.T) {
		checkFixture(t, namedRaw, false, namedStates, "Init", "Add")
	})
}

func checkFixture(t *testing.T, raw []byte, mbt bool, states int, initName, addName string) {
	t.Helper()
	checkRun(t, raw, 1, Healthy, mbt, -1, 1, states, []int64{0, 2, 4}, initName, addName)
	checkRun(t, raw, traceScale, Healthy, mbt, -1, traceScale, states, []int64{0, 2, 4}, initName, addName)
	checkRun(t, raw, 1, BrokenInit, mbt, 0, 1, 1, []int64{1}, initName, addName)
	checkRun(t, raw, traceScale, BrokenInit, mbt, 0, 1, 1, []int64{1}, initName, addName)
	checkRun(t, raw, 1, BrokenSecondAdd, mbt, 2, 1, states, []int64{0, 2, 5}, initName, addName)
	checkRun(t, raw, traceScale, BrokenSecondAdd, mbt, 2, 1, states, []int64{0, 2, 5}, initName, addName)
}

func checkRun(t *testing.T, raw []byte, n int, mode Mode, mbt bool, wantStep, wantDrivers, wantSteps int, counts []int64, initName, addName string) {
	t.Helper()
	direct := quintconnect.Replay(repeatRaw(raw, n), func() quintconnect.Driver {
		return New(mode, mbt)
	}, Config(mbt))
	checkVerdict(t, direct, wantStep)
	if wantStep >= 0 {
		m := mismatchOf(t, direct)
		if m.Trace != 0 || m.Field != "count" {
			t.Fatalf("mismatch trace %d field %s", m.Trace, m.Field)
		}
		switch wantStep {
		case 0:
			if m.Spec != "0" || m.Impl != "1" {
				t.Fatalf("broken-init values spec %s impl %s", m.Spec, m.Impl)
			}
		case 2:
			if m.Spec != "4" || m.Impl != "5" {
				t.Fatalf("later mismatch values spec %s impl %s", m.Spec, m.Impl)
			}
		}
	}

	tapes, err := recordReplay(raw, n, mode, mbt)
	checkVerdict(t, err, wantStep)
	if len(tapes) != wantDrivers {
		t.Fatalf("drivers constructed = %d, want %d", len(tapes), wantDrivers)
	}
	for i, tape := range tapes {
		if len(tape.calls) != wantSteps || len(tape.obs) != wantSteps {
			t.Fatalf("trace %d steps = %d obs = %d, want %d", i, len(tape.calls), len(tape.obs), wantSteps)
		}
		if i > 0 {
			continue
		}
		if tape.calls[0].action != initName {
			t.Fatalf("step 0 action %s, want %s", tape.calls[0].action, initName)
		}
		if _, ok := tape.calls[0].picks["n"]; ok {
			t.Fatal("init pick n was present; None must be omitted")
		}
		for s := 1; s < len(tape.calls); s++ {
			if tape.calls[s].action != addName {
				t.Fatalf("step %d action %s, want %s", s, tape.calls[s].action, addName)
			}
			if got := pickN(t, tape.calls[s].picks); got != 2 {
				t.Fatalf("step %d pick n = %d, want 2", s, got)
			}
		}
		for s, want := range counts {
			if got := observedCount(t, tape.obs[s]); got != want {
				t.Fatalf("step %d count = %d, want %d", s, got, want)
			}
		}
	}
}

func checkVerdict(tb testing.TB, err error, wantStep int) {
	tb.Helper()
	if wantStep < 0 {
		if err != nil {
			tb.Fatalf("verdict: got %v, want pass", err)
		}
		return
	}
	m := mismatchOf(tb, err)
	if m.Step != wantStep {
		tb.Fatalf("verdict: step %d, want %d (%v)", m.Step, wantStep, err)
	}
}

func mismatchOf(tb testing.TB, err error) *quintconnect.MismatchError {
	tb.Helper()
	var m *quintconnect.MismatchError
	if !errors.As(err, &m) {
		tb.Fatalf("got %v, want *MismatchError", err)
	}
	return m
}

func observedCount(t *testing.T, obs map[string]quintconnect.Value) int64 {
	t.Helper()
	v, ok := obs["count"]
	if !ok {
		t.Fatal("missing count observation")
	}
	n, err := v.AsInt64()
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func pickN(t *testing.T, picks map[string]quintconnect.Value) int64 {
	t.Helper()
	v, ok := picks["n"]
	if !ok {
		t.Fatal("missing pick n")
	}
	n, err := v.AsInt64()
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func repeatRaw(raw []byte, n int) [][]byte {
	out := make([][]byte, n)
	for i := range out {
		out[i] = raw
	}
	return out
}

type recordedCall struct {
	action string
	picks  map[string]quintconnect.Value
}

type traceTape struct {
	calls []recordedCall
	obs   []map[string]quintconnect.Value
}

type recordingDriver struct {
	inner *Counter
	tape  *traceTape
}

func (d *recordingDriver) Step(action string, picks map[string]quintconnect.Value) error {
	copied := make(map[string]quintconnect.Value, len(picks))
	for k, v := range picks {
		copied[k] = v
	}
	d.tape.calls = append(d.tape.calls, recordedCall{action: action, picks: copied})
	return d.inner.Step(action, picks)
}

func (d *recordingDriver) Observe() (map[string]quintconnect.Value, error) {
	got, err := d.inner.Observe()
	if err != nil {
		return nil, err
	}
	copied := make(map[string]quintconnect.Value, len(got))
	for k, v := range got {
		copied[k] = v
	}
	d.tape.obs = append(d.tape.obs, copied)
	return got, nil
}

// recordReplay runs the raw API once so a driver-only bench can repeat the
// calls Replay actually made. Parsing here is setup, not the Replay timed region.
func recordReplay(raw []byte, n int, mode Mode, mbt bool) ([]*traceTape, error) {
	tapes := make([]*traceTape, 0, n)
	err := quintconnect.Replay(repeatRaw(raw, n), func() quintconnect.Driver {
		tape := &traceTape{}
		tapes = append(tapes, tape)
		return &recordingDriver{inner: New(mode, mbt), tape: tape}
	}, Config(mbt))
	return tapes, err
}

func driveRecorded(tapes []*traceTape, mode Mode, mbt bool) (map[string]quintconnect.Value, error) {
	var obs map[string]quintconnect.Value
	for _, tape := range tapes {
		d := New(mode, mbt)
		for _, c := range tape.calls {
			if err := d.Step(c.action, c.picks); err != nil {
				return nil, err
			}
			var err error
			obs, err = d.Observe()
			if err != nil {
				return nil, err
			}
		}
	}
	return obs, nil
}
