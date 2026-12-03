package quintconnect

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestWideRecordParityAndLookup(t *testing.T) {
	n := wideRecordLimit + 8
	var b strings.Builder
	b.WriteString(`{"#meta":{"noise":1.5},"count":1.5`)
	for i := range n {
		fmt.Fprintf(&b, `,"f%02d":{"#bigint":"%d"}`, i, i)
	}
	b.WriteString(`,"caf\u00e9":1,"count":{"#bigint":"0"},"f00":{"#bigint":"9"}}`)
	raw := b.String()
	checkOneParity(t, raw)

	got, err := parseOne([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if !got.indexed {
		t.Fatal("wide record was not indexed")
	}
	count, ok := got.Field("count")
	if !ok || !count.Equal(Int64(0)) {
		t.Fatalf("count = %s ok=%v", count, ok)
	}
	overwritten, ok := got.Field("f00")
	if !ok || !overwritten.Equal(Int64(9)) {
		t.Fatalf("duplicate f00 = %s ok=%v", overwritten, ok)
	}
	cafe, ok := got.Field("café")
	if !ok || !cafe.Equal(Int64(1)) {
		t.Fatalf("escaped key = %s ok=%v", cafe, ok)
	}
	if _, ok := got.Field("#meta"); ok {
		t.Fatal("#meta was retained")
	}
	if _, ok := got.Field("missing"); ok {
		t.Fatal("missing field reported present")
	}
	for i := range n {
		name := fmt.Sprintf("f%02d", i)
		want := Int64(int64(i))
		if name == "f00" {
			want = Int64(9)
		}
		gotField, ok := got.Field(name)
		if !ok || !gotField.Equal(want) {
			t.Fatalf("%s = %s ok=%v", name, gotField, ok)
		}
	}

	built := map[string]Value{"count": Int64(0)}
	for i := range n {
		built[fmt.Sprintf("k%02d", i)] = Int64(int64(i))
	}
	rec := Record(built)
	if !rec.indexed {
		t.Fatal("Record did not index a wide map")
	}
	for name, want := range built {
		gotField, ok := rec.Field(name)
		if !ok || !gotField.Equal(want) {
			t.Fatalf("Record %s = %s ok=%v", name, gotField, ok)
		}
	}
	if _, ok := rec.Field("nope"); ok {
		t.Fatal("Record reported a missing field")
	}
}

func TestDeepFallbackParity(t *testing.T) {
	inners := []string{
		`1`,
		"\"\xff\"",
		`{"#bigint":"9007199254740993"}`,
		`{"#set":[2,1,2]}`,
		`{"#map":[[{"#bigint":"1"},true],[{"#bigint":"1"},false]]}`,
		`{"#map":[[{"#bigint":"1"},true],[{"#bigint":"1"},true]]}`,
		`{"#meta":1.5,"a":1}`,
		`{"#meta":1,"#bigint":"1"}`,
		`{"a":1.5,"a":2}`,
		`null`,
		`1.5`,
		`{"#nope":1}`,
		`"\uD83D\uDE00"`,
		`"a\'b"`,
		`"caf\u00e9"`,
	}
	for _, inner := range inners {
		for _, kind := range []string{"object", "array"} {
			shallow := wrapDepth(kind, 4, inner)
			deep := wrapDepth(kind, deepFallback+2, inner)
			t.Run(kind+"/"+inner, func(t *testing.T) {
				checkOneParity(t, shallow)
				checkOneParity(t, deep)
			})
		}
	}
}

func TestHighCardinalityStrings(t *testing.T) {
	n := internLimit * 3
	var b strings.Builder
	b.WriteByte('{')
	for i := range n {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `"k%03d":"v%03d"`, i, i)
	}
	b.WriteString(`,"esc":"caf\u00e9","k000":"last"}`)
	checkOneParity(t, b.String())

	got, err := parseOne([]byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	last, ok := got.Field("k000")
	if !ok || !last.Equal(String("last")) {
		t.Fatalf("duplicate string key = %s ok=%v", last, ok)
	}
	esc, ok := got.Field("esc")
	if !ok || !esc.Equal(String("café")) {
		t.Fatalf("esc = %s ok=%v", esc, ok)
	}

	var states []string
	for s := range 3 {
		var one strings.Builder
		one.WriteByte('{')
		for i := range n {
			if i > 0 {
				one.WriteByte(',')
			}
			fmt.Fprintf(&one, `"k%03d":%d`, i, s+i)
		}
		one.WriteByte('}')
		states = append(states, one.String())
	}
	checkTraceParity(t, `{"#meta":{"n":1.5},"states":[`+strings.Join(states, ",")+`]}`)
}

func TestReplayWidePicksAndUnobserved(t *testing.T) {
	n := wideRecordLimit + 4
	var picks strings.Builder
	picks.WriteString(`{"n":{"tag":"Some","value":{"#bigint":"2"}},"skip":{"tag":"None"},"plain":true`)
	for i := range n {
		fmt.Fprintf(&picks, `,"p%02d":{"#bigint":"%d"}`, i, i)
	}
	picks.WriteByte('}')

	var state strings.Builder
	state.WriteString(`{"#meta":{"noise":1.5},"count":1.5`)
	for i := range n {
		fmt.Fprintf(&state, `,"e%02d":%d`, i, i)
	}
	fmt.Fprintf(&state, `,"count":{"#bigint":"0"},"mbt::actionTaken":"init","mbt::nondetPicks":%s}`, picks.String())
	raw := itf(state.String())

	var got map[string]Value
	err := Replay([][]byte{[]byte(raw)}, func() Driver {
		return &pickObs{got: &got}
	}, Config{Observe: []string{"count"}})
	if err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Fatal("no picks")
	}
	if !got["n"].Equal(Int64(2)) {
		t.Fatalf("n = %s", got["n"])
	}
	if _, ok := got["skip"]; ok {
		t.Fatal("None pick was retained")
	}
	if !got["plain"].Equal(Bool(true)) {
		t.Fatalf("plain = %s", got["plain"])
	}
	for i := range n {
		name := fmt.Sprintf("p%02d", i)
		if !got[name].Equal(Int64(int64(i))) {
			t.Fatalf("%s = %s", name, got[name])
		}
	}

	err = Replay([][]byte{[]byte(raw)}, func() Driver {
		return &fixed{count: Int64(0)}
	}, Config{Observe: []string{"missing"}})
	var miss *MissingObservationError
	if !errors.As(err, &miss) || miss.Side != "trace" || miss.Field != "missing" {
		t.Fatalf("missing observation: %v", err)
	}

	invalid := []string{
		`,"extra":1.5`,
		`,"extra":null`,
		`,"extra":{"#nope":1}`,
		`,"extra":` + wrapDepth("array", deepFallback+2, `1.5`),
	}
	for _, tail := range invalid {
		bad := strings.TrimSuffix(state.String(), "}") + tail + "}"
		var built int
		err := Replay([][]byte{[]byte(itf(bad))}, func() Driver {
			built++
			return &fixed{count: Int64(0)}
		}, Config{Observe: []string{"count"}})
		if built != 0 || !errors.Is(err, ErrUnsupportedType) {
			t.Fatalf("unobserved %s: built %d err %v", tail, built, err)
		}
	}

	deepBadPick := strings.Replace(state.String(), `"plain":true`, `"plain":`+wrapDepth("object", deepFallback+2, `1.5`), 1)
	var built int
	err = Replay([][]byte{[]byte(itf(deepBadPick))}, func() Driver {
		built++
		return &fixed{count: Int64(0)}
	}, Config{Observe: []string{"count"}})
	if built != 0 || !errors.Is(err, ErrUnsupportedType) {
		t.Fatalf("invalid pick: built %d err %v", built, err)
	}
}

func TestReplayDeepObservedCount(t *testing.T) {
	depth := deepFallback
	var b strings.Builder
	b.WriteString(`{"mbt::actionTaken":"init","mbt::nondetPicks":{},"box":`)
	for range depth {
		b.WriteString(`{"box":`)
	}
	b.WriteString(`{"count":{"#bigint":"3"}}`)
	for range depth {
		b.WriteByte('}')
	}
	b.WriteByte('}')
	path := make([]string, depth+1)
	for i := range path {
		path[i] = "box"
	}
	err := Replay([][]byte{[]byte(itf(b.String()))}, func() Driver {
		return &fixed{count: Int64(3)}
	}, Config{Observe: []string{"count"}, StatePath: path})
	if err != nil {
		t.Fatal(err)
	}

	bad := strings.TrimSuffix(b.String(), "}") + `,"extra":` + wrapDepth("array", deepFallback+2, `null`) + `}`
	var built int
	err = Replay([][]byte{[]byte(itf(bad))}, func() Driver {
		built++
		return &fixed{count: Int64(3)}
	}, Config{Observe: []string{"count"}, StatePath: path})
	if built != 0 || !errors.Is(err, ErrUnsupportedType) {
		t.Fatalf("deep unobserved null: built %d err %v", built, err)
	}
}

type pickObs struct{ got *map[string]Value }

func (p *pickObs) Step(_ string, picks map[string]Value) error {
	*p.got = picks
	return nil
}

func (p *pickObs) Observe() (map[string]Value, error) {
	return map[string]Value{"count": Int64(0)}, nil
}

func wrapDepth(kind string, depth int, inner string) string {
	var b strings.Builder
	switch kind {
	case "object":
		for range depth {
			b.WriteString(`{"a":`)
		}
		b.WriteString(inner)
		for range depth {
			b.WriteByte('}')
		}
	case "array":
		for range depth {
			b.WriteByte('[')
		}
		b.WriteString(inner)
		for range depth {
			b.WriteByte(']')
		}
	default:
		panic(kind)
	}
	return b.String()
}
