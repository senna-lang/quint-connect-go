package example

import (
	"bytes"
	"errors"
	"fmt"
	"math/big"
	"testing"

	"github.com/senna-lang/quint-connect-go"
)

// box is a real adapter: observations are built from its own fields, and
// noninteger picks are read with AsString and AsBool. It does not unmarshal
// the trace's observation fields.
type box struct {
	label string
	ok    bool
	log   []string
	tags  []string
	seen  int
	lieAt int
}

func (b *box) Step(action string, picks map[string]quintconnect.Value) error {
	switch action {
	case "init":
		b.label = "ready"
		b.ok = true
		b.log = nil
		b.tags = []string{"a", "b"}
	case "note":
		msg, ok := picks["msg"]
		if !ok {
			return fmt.Errorf("missing recorded pick msg")
		}
		s, ok := msg.AsString()
		if !ok {
			return fmt.Errorf("recorded pick msg is not a string")
		}
		flag, ok := picks["flag"]
		if !ok {
			return fmt.Errorf("missing recorded pick flag")
		}
		f, ok := flag.AsBool()
		if !ok {
			return fmt.Errorf("recorded pick flag is not a bool")
		}
		b.label = s
		b.ok = f
		b.log = append(b.log, s)
	default:
		return fmt.Errorf("unexpected action %s", action)
	}
	b.seen++
	return nil
}

func (b *box) Observe() (map[string]quintconnect.Value, error) {
	ok := b.ok
	if b.lieAt >= 0 && b.seen-1 == b.lieAt {
		ok = !ok
	}
	items := make([]quintconnect.Value, len(b.log))
	for i, s := range b.log {
		items[i] = quintconnect.String(s)
	}
	tags := make([]quintconnect.Value, len(b.tags))
	for i, s := range b.tags {
		tags[i] = quintconnect.String(s)
	}
	return map[string]quintconnect.Value{
		"ok":    quintconnect.Bool(ok),
		"label": quintconnect.String(b.label),
		"note": quintconnect.Record(map[string]quintconnect.Value{
			"label": quintconnect.String(b.label),
			"ok":    quintconnect.Bool(ok),
		}),
		"log":  quintconnect.List(items...),
		"tags": quintconnect.Set(tags...),
	}, nil
}

func boxConfig() quintconnect.Config {
	return quintconnect.Config{Observe: []string{"ok", "label", "note", "log", "tags"}}
}

// Trace orders and a duplicate differ from the driver's own tag slice.
// A pass is equality of the values the driver computed, not a copy of these bytes.
func nonintegerTrace() []byte {
	return []byte(`{"#meta":{"format":"ITF"},"states":[` +
		`{"#meta":{"index":0},"label":"ready","ok":true,"note":{"ok":true,"label":"ready"},"log":[],"tags":{"#set":["b","a"]},"mbt::actionTaken":"init","mbt::nondetPicks":{}},` +
		`{"#meta":{"index":1},"label":"noted","ok":true,"note":{"label":"noted","ok":true},"log":["noted"],"tags":{"#set":["a","b"]},"mbt::actionTaken":"note","mbt::nondetPicks":{"flag":true,"msg":"noted"}},` +
		`{"#meta":{"index":2},"label":"done","ok":false,"note":{"label":"done","ok":false},"log":["noted","done"],"tags":{"#set":["b","a","a"]},"mbt::actionTaken":"note","mbt::nondetPicks":{"msg":"done","flag":false}}` +
		`]}`)
}

func TestNonintegerObservations(t *testing.T) {
	raw := nonintegerTrace()
	err := quintconnect.Replay([][]byte{raw}, func() quintconnect.Driver {
		return &box{lieAt: -1}
	}, boxConfig())
	if err != nil {
		t.Fatal(err)
	}

	err = quintconnect.Replay([][]byte{raw}, func() quintconnect.Driver {
		return &box{lieAt: 1}
	}, boxConfig())
	var mismatch *quintconnect.MismatchError
	if !errors.As(err, &mismatch) {
		t.Fatalf("transient divergence: %v", err)
	}
	if mismatch.Step != 1 || mismatch.Field != "ok" || mismatch.Trace != 0 {
		t.Fatalf("mismatch = %+v", mismatch)
	}
}

func TestPublicCodecRoundTripAndOrder(t *testing.T) {
	n, ok := new(big.Int).SetString("9007199254740993", 10)
	if !ok {
		t.Fatal("literal")
	}
	built := quintconnect.Record(map[string]quintconnect.Value{
		"label": quintconnect.String("a\"b"),
		"ok":    quintconnect.Bool(true),
		"n":     quintconnect.Integer(n),
		"log":   quintconnect.List(quintconnect.String("noted"), quintconnect.Bool(false)),
		"pair":  quintconnect.Tuple(quintconnect.String("a"), quintconnect.Bool(true)),
		"tags":  quintconnect.Set(quintconnect.String("b"), quintconnect.String("a"), quintconnect.String("b")),
	})
	raw, err := built.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	var back quintconnect.Value
	if err := back.UnmarshalJSON(raw); err != nil {
		t.Fatal(err)
	}
	if !built.Equal(back) {
		t.Fatalf("round trip %s", raw)
	}
	again, err := back.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, again) {
		t.Fatalf("unstable %s vs %s", raw, again)
	}
	got, ok := back.Field("n")
	if !ok {
		t.Fatal("missing n")
	}
	gi, ok := got.AsInteger()
	if !ok || gi.Cmp(n) != 0 {
		t.Fatalf("integer = %v", gi)
	}

	var fromNum quintconnect.Value
	if err := fromNum.UnmarshalJSON([]byte("9007199254740993")); err != nil {
		t.Fatal(err)
	}
	if !fromNum.Equal(quintconnect.Integer(n)) || fromNum.Equal(quintconnect.Int64(9007199254740992)) {
		t.Fatal("json integer truncated or diverged")
	}
	numRaw, err := fromNum.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if string(numRaw) != `{"#bigint":"9007199254740993"}` {
		t.Fatalf("canonical = %s", numRaw)
	}

	list := quintconnect.List(quintconnect.Bool(true))
	tup := quintconnect.Tuple(quintconnect.Bool(true))
	set := quintconnect.Set(quintconnect.Bool(true))
	rec := quintconnect.Record(map[string]quintconnect.Value{"k": quintconnect.Bool(true)})
	mp, err := quintconnect.Map(quintconnect.String("k"), quintconnect.Bool(true))
	if err != nil {
		t.Fatal(err)
	}
	if list.Equal(tup) || list.Equal(set) || tup.Equal(set) || rec.Equal(mp) {
		t.Fatal("kinds collapsed")
	}
	for _, v := range []quintconnect.Value{list, tup, set, rec, mp, built} {
		encoded, err := v.MarshalJSON()
		if err != nil {
			t.Fatal(err)
		}
		var decoded quintconnect.Value
		if err := decoded.UnmarshalJSON(encoded); err != nil {
			t.Fatalf("%s: %v", encoded, err)
		}
		if !v.Equal(decoded) {
			t.Fatalf("round trip %s", encoded)
		}
	}

	left := quintconnect.Set(quintconnect.String("b"), quintconnect.String("a"), quintconnect.String("b"))
	right := quintconnect.Set(quintconnect.String("a"), quintconnect.String("b"))
	if !left.Equal(right) {
		t.Fatal("set order or duplicate survived")
	}
	lb, err := left.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	rb, err := right.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(lb, rb) || string(lb) != `{"#set":["a","b"]}` {
		t.Fatalf("set canonical = %s vs %s", lb, rb)
	}
	m1, err := quintconnect.Map(quintconnect.String("z"), quintconnect.Bool(true), quintconnect.String("a"), quintconnect.Bool(false))
	if err != nil {
		t.Fatal(err)
	}
	m2, err := quintconnect.Map(quintconnect.String("a"), quintconnect.Bool(false), quintconnect.String("z"), quintconnect.Bool(true))
	if err != nil {
		t.Fatal(err)
	}
	if !m1.Equal(m2) {
		t.Fatal("map order survived")
	}
	mb1, err := m1.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	mb2, err := m2.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(mb1, mb2) {
		t.Fatalf("map canonical = %s vs %s", mb1, mb2)
	}
	var reversed quintconnect.Value
	if err := reversed.UnmarshalJSON([]byte(`{"#map":[[{"#bigint":"2"},false],[{"#bigint":"1"},true]]}`)); err != nil {
		t.Fatal(err)
	}
	forward, err := quintconnect.Map(quintconnect.Int64(1), quintconnect.Bool(true), quintconnect.Int64(2), quintconnect.Bool(false))
	if err != nil {
		t.Fatal(err)
	}
	if !reversed.Equal(forward) {
		t.Fatal("unmarshaled map kept input order")
	}

	var ambiguous quintconnect.Value
	err = ambiguous.UnmarshalJSON([]byte(`{"#map":[[{"#bigint":"1"},true],[{"#bigint":"1"},false]]}`))
	if !errors.Is(err, quintconnect.ErrUnsupportedType) {
		t.Fatalf("ambiguous map = %v", err)
	}
}
