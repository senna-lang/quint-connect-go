package quintconnect

import (
	"errors"
	"math/big"
	"testing"
)

func TestCodecRoundTripAndKinds(t *testing.T) {
	samples := []string{
		`true`,
		`false`,
		`""`,
		`"a\"b\\c"`,
		`"caf\u00e9"`,
		`{"#bigint":"0"}`,
		`{"#bigint":"-42"}`,
		`{"#bigint":"9007199254740993"}`,
		`[]`,
		`{"#tup":[]}`,
		`{"#set":[]}`,
		`{"#map":[]}`,
		`{}`,
		`["a",true,{"#bigint":"1"}]`,
		`{"#tup":["a",true]}`,
		`{"#set":[{"#bigint":"2"},{"#bigint":"1"},{"#bigint":"2"}]}`,
		`{"#map":[[{"#bigint":"2"},false],[{"#bigint":"1"},true]]}`,
		`{"label":"ready","ok":true,"n":{"#bigint":"9007199254740993"}}`,
		`{"a":1}`,
	}
	seen := map[string]Value{}
	for _, s := range samples {
		var v Value
		if err := v.UnmarshalJSON([]byte(s)); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
		out, err := v.MarshalJSON()
		if err != nil {
			t.Fatalf("%s: marshal: %v", s, err)
		}
		var again Value
		if err := again.UnmarshalJSON(out); err != nil {
			t.Fatalf("%s -> %s: %v", s, out, err)
		}
		if !v.Equal(again) {
			t.Fatalf("%s -> %s not equal to %s", s, out, again)
		}
		out2, err := again.MarshalJSON()
		if err != nil {
			t.Fatal(err)
		}
		if string(out) != string(out2) {
			t.Fatalf("unstable %s vs %s", out, out2)
		}
		seen[s] = v
	}

	list := seen[`["a",true,{"#bigint":"1"}]`]
	tup := seen[`{"#tup":["a",true]}`]
	if list.Equal(tup) {
		t.Fatal("list and tuple collapsed")
	}
	empties := []Value{seen[`[]`], seen[`{"#tup":[]}`], seen[`{"#set":[]}`], seen[`{"#map":[]}`], seen[`{}`]}
	for i := range empties {
		for j := i + 1; j < len(empties); j++ {
			if empties[i].Equal(empties[j]) {
				t.Fatalf("empty forms %d and %d collapsed", i, j)
			}
		}
	}

	n, ok := new(big.Int).SetString("9007199254740993", 10)
	if !ok {
		t.Fatal("literal")
	}
	var fromNum Value
	if err := fromNum.UnmarshalJSON([]byte("9007199254740993")); err != nil {
		t.Fatal(err)
	}
	if !fromNum.Equal(Integer(n)) || fromNum.Equal(Int64(9007199254740992)) {
		t.Fatal("json integer was truncated or diverged from #bigint")
	}
	numRaw, err := fromNum.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if string(numRaw) != `{"#bigint":"9007199254740993"}` {
		t.Fatalf("canonical integer = %s", numRaw)
	}

	s, ok := String("a\"b\\c").AsString()
	if !ok || s != "a\"b\\c" {
		t.Fatalf("string = %q ok=%v", s, ok)
	}
	if _, ok := String("x").AsBool(); ok {
		t.Fatal("string reported as bool")
	}
	b, ok := Bool(false).AsBool()
	if !ok || b {
		t.Fatalf("bool = %v ok=%v", b, ok)
	}
	if _, ok := Bool(true).AsString(); ok {
		t.Fatal("bool reported as string")
	}
	label, ok := Record(map[string]Value{"label": String("ready")}).Field("label")
	if !ok {
		t.Fatal("missing field")
	}
	if got, ok := label.AsString(); !ok || got != "ready" {
		t.Fatalf("field = %s ok=%v", label, ok)
	}
}

func TestCanonicalSetAndMap(t *testing.T) {
	if !Set(Int64(2), Int64(1), Int64(2)).Equal(Set(Int64(1), Int64(2))) {
		t.Fatal("set duplicates or order survived")
	}
	left, err := Map(String("z"), Bool(true), String("a"), Bool(false))
	if err != nil {
		t.Fatal(err)
	}
	right, err := Map(String("a"), Bool(false), String("z"), Bool(true))
	if err != nil {
		t.Fatal(err)
	}
	if !left.Equal(right) {
		t.Fatal("map order survived")
	}
	lb, err := left.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	rb, err := right.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if string(lb) != string(rb) || string(lb) != `{"#map":[["a",false],["z",true]]}` {
		t.Fatalf("map canonical = %s vs %s", lb, rb)
	}
	same, err := Map(Int64(1), Bool(true), Int64(1), Bool(true))
	if err != nil {
		t.Fatal(err)
	}
	one, err := Map(Int64(1), Bool(true))
	if err != nil {
		t.Fatal(err)
	}
	if !same.Equal(one) {
		t.Fatal("equal duplicate map key was kept")
	}
	if _, err := Map(Int64(1), Bool(true), Int64(1), Bool(false)); !errors.Is(err, ErrUnsupportedType) {
		t.Fatalf("conflicting map = %v", err)
	}
	var ambiguous Value
	err = ambiguous.UnmarshalJSON([]byte(`{"#map":[[{"#bigint":"1"},true],[{"#bigint":"1"},false]]}`))
	if !errors.Is(err, ErrUnsupportedType) {
		t.Fatalf("ambiguous ITF map = %v", err)
	}

	var nested Value
	err = nested.UnmarshalJSON([]byte(`{"#set":[{"#map":[[{"#bigint":"1"},true],[{"#bigint":"2"},false]]},{"#map":[[{"#bigint":"2"},false],[{"#bigint":"1"},true]]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	inner, err := Map(Int64(2), Bool(false), Int64(1), Bool(true))
	if err != nil {
		t.Fatal(err)
	}
	if !nested.Equal(Set(inner)) {
		t.Fatalf("nested set = %s", nested)
	}
	err = ambiguous.UnmarshalJSON([]byte(`{"#map":[[{"#set":[{"#bigint":"1"},{"#bigint":"2"}]},true],[{"#set":[{"#bigint":"2"},{"#bigint":"1"}]},false]]}`))
	if !errors.Is(err, ErrUnsupportedType) {
		t.Fatalf("set-key conflict = %v", err)
	}
	var collapsed Value
	err = collapsed.UnmarshalJSON([]byte(`{"#map":[[{"#set":[{"#bigint":"1"},{"#bigint":"2"}]},true],[{"#set":[{"#bigint":"2"},{"#bigint":"1"}]},true]]}`))
	if err != nil {
		t.Fatal(err)
	}
	want, err := Map(Set(Int64(2), Int64(1)), Bool(true))
	if err != nil {
		t.Fatal(err)
	}
	if !collapsed.Equal(want) {
		t.Fatalf("collapsed set key = %s", collapsed)
	}
}
