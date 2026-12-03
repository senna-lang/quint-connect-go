package quintconnect

import (
	"errors"
	"math/big"
	"sort"
	"strings"
	"testing"
)

func TestReplayEmptyInput(t *testing.T) {
	cfg := Config{Observe: []string{"count"}}
	var built int
	newDriver := func() Driver {
		built++
		return &fixed{count: Int64(0)}
	}
	cases := []struct {
		name   string
		corpus [][]byte
	}{
		{"nil corpus", nil},
		{"empty corpus", [][]byte{}},
		{"blank trace", [][]byte{{}}},
		{"whitespace trace", [][]byte{[]byte(" \n\t")}},
		{"no states", [][]byte{[]byte(`{"states":[]}`)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := Replay(tc.corpus, newDriver, cfg)
			if !errors.Is(err, ErrEmptyCorpus) {
				t.Fatalf("err = %v, want ErrEmptyCorpus", err)
			}
		})
	}
	if built != 0 {
		t.Fatalf("driver constructed %d times for empty input", built)
	}
}

func TestReplayMissingFields(t *testing.T) {
	cfg := Config{Observe: []string{"count"}}
	drv := func() Driver { return &fixed{count: Int64(0)} }
	cases := []struct {
		name string
		raw  string
		want error
	}{
		{"not an object", `[]`, ErrMissingField},
		{"missing states", `{"vars":[]}`, ErrMissingField},
		{"null states", `{"states":null}`, ErrMissingField},
		{"missing action", itf(`{"#meta":{"index":0},"count":{"#bigint":"0"},"mbt::nondetPicks":{}}`), ErrMissingField},
		{"missing picks", itf(`{"#meta":{"index":0},"count":{"#bigint":"0"},"mbt::actionTaken":"init"}`), ErrMissingField},
		{"anonymous action", itf(`{"#meta":{"index":0},"count":{"#bigint":"0"},"mbt::actionTaken":"","mbt::nondetPicks":{}}`), ErrAnonymousAction},
		{"missing action path", itf(`{"#meta":{"index":0},"count":{"#bigint":"0"}}`), ErrMissingField},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := cfg
			if tc.name == "missing action path" {
				c.ActionPath = []string{"act"}
			}
			err := Replay([][]byte{[]byte(tc.raw)}, drv, c)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestReplayMissingObservationsEitherSide(t *testing.T) {
	raw := itf(`{"#meta":{"index":0},"mbt::actionTaken":"init","mbt::nondetPicks":{}}`)
	err := Replay([][]byte{[]byte(raw)}, func() Driver { return &fixed{count: Int64(0)} }, Config{Observe: []string{"count"}})
	var miss *MissingObservationError
	if !errors.As(err, &miss) || miss.Side != "trace" || miss.Field != "count" || miss.Step != 0 {
		t.Fatalf("trace side: %v", err)
	}

	raw = itf(`{"#meta":{"index":0},"count":{"#bigint":"0"},"mbt::actionTaken":"init","mbt::nondetPicks":{}}`)
	err = Replay([][]byte{[]byte(raw)}, func() Driver { return omitCount{} }, Config{Observe: []string{"count"}})
	if !errors.As(err, &miss) || miss.Side != "driver" || miss.Field != "count" || miss.Step != 0 {
		t.Fatalf("driver side: %v", err)
	}

	err = Replay([][]byte{[]byte(raw)}, func() Driver { return failObserve{} }, Config{Observe: []string{"count"}})
	if !errors.Is(err, ErrMissingObservation) {
		t.Fatalf("driver error: %v", err)
	}

	err = Replay([][]byte{[]byte(raw)}, func() Driver { return &fixed{count: Int64(0)} }, Config{})
	if !errors.Is(err, ErrMissingObservation) {
		t.Fatalf("empty observe config: %v", err)
	}
}

func TestReplayUnsupportedTypes(t *testing.T) {
	cases := []string{
		itf(`{"#meta":{"index":0},"count":1.5,"mbt::actionTaken":"init","mbt::nondetPicks":{}}`),
		itf(`{"#meta":{"index":0},"count":1e2,"mbt::actionTaken":"init","mbt::nondetPicks":{}}`),
		itf(`{"#meta":{"index":0},"count":null,"mbt::actionTaken":"init","mbt::nondetPicks":{}}`),
		itf(`{"#meta":{"index":0},"count":{"#unserializable":"Int"},"mbt::actionTaken":"init","mbt::nondetPicks":{}}`),
		itf(`{"#meta":{"index":0},"count":{"#bigint":"0"},"extra":{"#nope":1},"mbt::actionTaken":"init","mbt::nondetPicks":{}}`),
		itf(`{"#meta":{"index":0},"count":{"#map":[[{"#bigint":"1"},true],[{"#bigint":"1"},false]]},"mbt::actionTaken":"init","mbt::nondetPicks":{}}`),
	}
	for _, raw := range cases {
		err := Replay([][]byte{[]byte(raw)}, func() Driver { return &fixed{count: Int64(0)} }, Config{Observe: []string{"count"}})
		if !errors.Is(err, ErrUnsupportedType) {
			t.Fatalf("raw %s: err = %v", raw, err)
		}
	}
}

func TestReplayNoFloatTruncation(t *testing.T) {
	const lit = "9007199254740993"
	n, ok := new(big.Int).SetString(lit, 10)
	if !ok {
		t.Fatal("bad literal")
	}
	raw := itf(`{"#meta":{"index":0},"count":` + lit + `,"mbt::actionTaken":"init","mbt::nondetPicks":{}}`)
	err := Replay([][]byte{[]byte(raw)}, func() Driver { return &fixed{count: Integer(n)} }, Config{Observe: []string{"count"}})
	if err != nil {
		t.Fatal(err)
	}
	raw = itf(`{"#meta":{"index":0},"count":{"#bigint":"` + lit + `"},"mbt::actionTaken":"init","mbt::nondetPicks":{}}`)
	err = Replay([][]byte{[]byte(raw)}, func() Driver { return &fixed{count: Integer(n)} }, Config{Observe: []string{"count"}})
	if err != nil {
		t.Fatal(err)
	}
	// A truncated float64 reading of the same literal must not compare equal.
	truncated := int64(9007199254740992)
	if Integer(n).Equal(Int64(truncated)) {
		t.Fatal("exact integer compared equal to the float64 truncation")
	}
}

func TestReplayIsolation(t *testing.T) {
	raw := []byte(itf(
		`{"#meta":{"index":0},"count":{"#bigint":"0"},"mbt::actionTaken":"init","mbt::nondetPicks":{}}`,
		`{"#meta":{"index":1},"count":{"#bigint":"2"},"mbt::actionTaken":"step","mbt::nondetPicks":{"n":{"tag":"Some","value":{"#bigint":"2"}}}}`,
	))
	var ids []*isolated
	err := Replay([][]byte{raw, raw}, func() Driver {
		d := &isolated{}
		ids = append(ids, d)
		return d
	}, Config{Observe: []string{"count"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 || ids[0] == ids[1] {
		t.Fatalf("drivers = %v", ids)
	}
	if ids[0].steps != 2 || ids[1].steps != 2 {
		t.Fatalf("steps leaked or skipped: %+v %+v", ids[0], ids[1])
	}
	if ids[1].sawForeign {
		t.Fatal("second trace observed the first driver's state")
	}
}

func TestReplayRecordedNondet(t *testing.T) {
	raw := []byte(itf(
		`{"#meta":{"index":0},"count":{"#bigint":"0"},"mbt::actionTaken":"init","mbt::nondetPicks":{"n":{"tag":"None","value":{"#tup":[]}},"m":{"tag":"None","value":{"#tup":[]}}}}`,
		`{"#meta":{"index":1},"count":{"#bigint":"2"},"mbt::actionTaken":"step","mbt::nondetPicks":{"n":{"tag":"Some","value":{"#bigint":"2"}},"m":{"tag":"None","value":{"#tup":[]}}}}`,
		`{"#meta":{"index":2},"count":{"#bigint":"5"},"mbt::actionTaken":"step","mbt::nondetPicks":{"n":{"tag":"Some","value":{"#bigint":"3"}},"m":{"tag":"Some","value":{"#bigint":"7"}}}}`,
	))
	var seen []spyStep
	drv := func() Driver { return &spy{seen: &seen, count: big.NewInt(0)} }
	cfg := Config{Observe: []string{"count"}}
	if err := Replay([][]byte{raw}, drv, cfg); err != nil {
		t.Fatal(err)
	}
	again := append([]spyStep(nil), seen...)
	seen = nil
	if err := Replay([][]byte{raw}, drv, cfg); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 3 || len(again) != 3 {
		t.Fatalf("picks = %v then %v", again, seen)
	}
	for i := range seen {
		if seen[i].action != again[i].action || seen[i].picks != again[i].picks {
			t.Fatalf("replay redrew picks: %v vs %v", again[i], seen[i])
		}
	}
	if seen[0].picks != "" {
		t.Fatalf("None picks leaked into init: %q", seen[0].picks)
	}
	if seen[1].picks != "n=2" || seen[2].picks != "m=7,n=3" {
		t.Fatalf("recorded picks = %q, %q", seen[1].picks, seen[2].picks)
	}
}

func TestValueEqualityIgnoresCollectionOrder(t *testing.T) {
	a := mustValue(`{"#set":[{"#bigint":"1"},{"#bigint":"2"}]}`)
	b := mustValue(`{"#set":[{"#bigint":"2"},{"#bigint":"1"}]}`)
	if !a.Equal(b) {
		t.Fatalf("sets %s and %s", a, b)
	}
	ma := mustValue(`{"#map":[[{"#bigint":"1"},true],[{"#bigint":"2"},false]]}`)
	mb := mustValue(`{"#map":[[{"#bigint":"2"},false],[{"#bigint":"1"},true]]}`)
	if !ma.Equal(mb) {
		t.Fatalf("maps %s and %s", ma, mb)
	}
}

func itf(states ...string) string {
	return `{"#meta":{"format":"ITF"},"states":[` + strings.Join(states, ",") + `]}`
}

func mustValue(s string) Value {
	var v Value
	if err := v.UnmarshalJSON([]byte(s)); err != nil {
		panic(err)
	}
	return v
}

type fixed struct{ count Value }

func (f *fixed) Step(string, map[string]Value) error { return nil }
func (f *fixed) Observe() (map[string]Value, error) {
	return map[string]Value{"count": f.count}, nil
}

type omitCount struct{}

func (omitCount) Step(string, map[string]Value) error { return nil }
func (omitCount) Observe() (map[string]Value, error)  { return map[string]Value{}, nil }

type failObserve struct{}

func (failObserve) Step(string, map[string]Value) error { return nil }
func (failObserve) Observe() (map[string]Value, error) {
	return nil, ErrMissingObservation
}

type isolated struct {
	steps      int
	count      *big.Int
	sawForeign bool
}

func (d *isolated) Step(action string, picks map[string]Value) error {
	if d.steps == 0 && d.count != nil {
		d.sawForeign = true
	}
	d.steps++
	switch action {
	case "init":
		d.count = big.NewInt(0)
	case "step":
		n, ok := picks["n"].AsInteger()
		if !ok {
			return errors.New("missing n")
		}
		d.count = new(big.Int).Add(d.count, n)
	default:
		return errors.New(action)
	}
	return nil
}

func (d *isolated) Observe() (map[string]Value, error) {
	return map[string]Value{"count": Integer(d.count)}, nil
}

type spyStep struct {
	action string
	picks  string
}

type spy struct {
	seen  *[]spyStep
	count *big.Int
}

func (s *spy) Step(action string, picks map[string]Value) error {
	names := make([]string, 0, len(picks))
	for name := range picks {
		names = append(names, name)
	}
	sort.Strings(names)
	parts := make([]string, len(names))
	for i, name := range names {
		parts[i] = name + "=" + picks[name].String()
	}
	*s.seen = append(*s.seen, spyStep{action: action, picks: strings.Join(parts, ",")})
	switch action {
	case "init":
		s.count = big.NewInt(0)
	case "step":
		n, ok := picks["n"].AsInteger()
		if !ok {
			return errors.New("missing n")
		}
		s.count = new(big.Int).Add(s.count, n)
	}
	return nil
}

func (s *spy) Observe() (map[string]Value, error) {
	return map[string]Value{"count": Integer(s.count)}, nil
}

func TestReplayMalformedLaterTraceBeforeAction(t *testing.T) {
	good := itf(`{"count":{"#bigint":"0"},"mbt::actionTaken":"init","mbt::nondetPicks":{}}`)
	var built int
	err := Replay([][]byte{[]byte(good), []byte(`{`)}, func() Driver {
		built++
		return &fixed{count: Int64(0)}
	}, Config{Observe: []string{"count"}})
	if built != 0 {
		t.Fatalf("driver constructed %d times before later-trace validation", built)
	}
	if err == nil || !strings.Contains(err.Error(), "trace 1") {
		t.Fatalf("err = %v", err)
	}

	bad := itf(`{"count":1.5,"mbt::actionTaken":"init","mbt::nondetPicks":{}}`)
	err = Replay([][]byte{[]byte(good), []byte(bad)}, func() Driver {
		built++
		return &fixed{count: Int64(0)}
	}, Config{Observe: []string{"count"}})
	if built != 0 || !errors.Is(err, ErrUnsupportedType) || !strings.Contains(err.Error(), "trace 1") {
		t.Fatalf("later unsupported: built %d err %v", built, err)
	}
}

func TestReplayActionBeforeObservation(t *testing.T) {
	var log []string
	raw := itf(`{"mbt::actionTaken":"init","mbt::nondetPicks":{}}`)
	err := Replay([][]byte{[]byte(raw)}, func() Driver {
		return &orderDriver{log: &log}
	}, Config{Observe: []string{"count"}})
	var miss *MissingObservationError
	if !errors.As(err, &miss) || miss.Side != "trace" || miss.Step != 0 {
		t.Fatalf("err = %v", err)
	}
	if strings.Join(log, ",") != "step" {
		t.Fatalf("order = %v", log)
	}

	log = nil
	raw = itf(`{"count":{"#bigint":"0"},"mbt::actionTaken":"init","mbt::nondetPicks":{}}`)
	err = Replay([][]byte{[]byte(raw)}, func() Driver {
		return &orderDriver{log: &log, omit: true}
	}, Config{Observe: []string{"count"}})
	if !errors.As(err, &miss) || miss.Side != "driver" {
		t.Fatalf("driver missing: %v", err)
	}
	if strings.Join(log, ",") != "step,observe" {
		t.Fatalf("order = %v", log)
	}

	log = nil
	err = Replay([][]byte{[]byte(raw)}, func() Driver {
		return &orderDriver{log: &log, failStep: true}
	}, Config{Observe: []string{"count"}})
	if err == nil || strings.Join(log, ",") != "step" {
		t.Fatalf("step failure order %v err %v", log, err)
	}
}

func TestReplayPickMapRetained(t *testing.T) {
	raw := []byte(itf(
		`{"count":{"#bigint":"0"},"mbt::actionTaken":"init","mbt::nondetPicks":{}}`,
		`{"count":{"#bigint":"2"},"mbt::actionTaken":"step","mbt::nondetPicks":{"n":{"tag":"Some","value":{"#bigint":"2"}}}}`,
	))
	var kept []map[string]Value
	err := Replay([][]byte{raw}, func() Driver {
		return &retainPicks{kept: &kept, count: big.NewInt(0)}
	}, Config{Observe: []string{"count"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(kept) != 2 || kept[0] == nil || kept[1] == nil {
		t.Fatalf("picks = %#v", kept)
	}
	kept[1]["n"] = Int64(9)
	kept[1]["extra"] = Bool(true)
	if _, ok := kept[0]["n"]; ok {
		t.Fatal("init map aliased the later pick map")
	}
	again := append([]map[string]Value(nil), kept...)
	kept = nil
	if err := Replay([][]byte{raw}, func() Driver {
		return &retainPicks{kept: &kept, count: big.NewInt(0)}
	}, Config{Observe: []string{"count"}}); err != nil {
		t.Fatal(err)
	}
	if kept[1]["n"].Equal(again[1]["n"]) {
		t.Fatal("retained mutation leaked into the next replay")
	}
}

func TestReplayStatePathHidesReservedRoot(t *testing.T) {
	raw := itf(`{"box":{"count":{"#bigint":"3"}},"count":{"#bigint":"9"},"mbt::actionTaken":"init","mbt::nondetPicks":{}}`)
	err := Replay([][]byte{[]byte(raw)}, func() Driver {
		return &fixed{count: Int64(3)}
	}, Config{Observe: []string{"count"}, StatePath: []string{"box"}})
	if err != nil {
		t.Fatal(err)
	}
	err = Replay([][]byte{[]byte(raw)}, func() Driver {
		return &fixed{count: Int64(0)}
	}, Config{Observe: []string{"mbt::actionTaken"}})
	var miss *MissingObservationError
	if !errors.As(err, &miss) || miss.Side != "trace" || miss.Field != "mbt::actionTaken" {
		t.Fatalf("reserved root: %v", err)
	}
}

func TestReplayValidatesUnobservedStateField(t *testing.T) {
	raw := itf(`{"count":{"#bigint":"0"},"extra":1.5,"mbt::actionTaken":"init","mbt::nondetPicks":{}}`)
	var built int
	err := Replay([][]byte{[]byte(raw)}, func() Driver {
		built++
		return &fixed{count: Int64(0)}
	}, Config{Observe: []string{"count"}})
	if built != 0 || !errors.Is(err, ErrUnsupportedType) {
		t.Fatalf("unobserved field: built %d err %v", built, err)
	}
	raw = itf(`{"#meta":{"n":1.5},"count":{"#bigint":"0"},"mbt::actionTaken":"init","mbt::nondetPicks":{}}`)
	built = 0
	err = Replay([][]byte{[]byte(raw)}, func() Driver {
		built++
		return &fixed{count: Int64(0)}
	}, Config{Observe: []string{"count"}})
	if err != nil || built != 1 {
		t.Fatalf("meta float: built %d err %v", built, err)
	}
}

type orderDriver struct {
	log      *[]string
	omit     bool
	failStep bool
}

func (d *orderDriver) Step(string, map[string]Value) error {
	*d.log = append(*d.log, "step")
	if d.failStep {
		return errors.New("step failed")
	}
	return nil
}

func (d *orderDriver) Observe() (map[string]Value, error) {
	*d.log = append(*d.log, "observe")
	if d.omit {
		return map[string]Value{}, nil
	}
	return map[string]Value{"count": Int64(0)}, nil
}

type retainPicks struct {
	kept  *[]map[string]Value
	count *big.Int
}

func (d *retainPicks) Step(action string, picks map[string]Value) error {
	*d.kept = append(*d.kept, picks)
	picks["touched"] = Bool(true)
	switch action {
	case "init":
		d.count = big.NewInt(0)
	case "step":
		n, ok := picks["n"].AsInteger()
		if !ok {
			return errors.New("missing n")
		}
		d.count = new(big.Int).Add(d.count, n)
	}
	return nil
}

func (d *retainPicks) Observe() (map[string]Value, error) {
	return map[string]Value{"count": Integer(d.count)}, nil
}
