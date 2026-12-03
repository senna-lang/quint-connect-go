package example

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"testing"

	lru "github.com/hashicorp/golang-lru/v2"
	quintconnect "github.com/senna-lang/quint-connect-go"
)

// lruDriver adapts hashicorp/golang-lru/v2 to quintconnect.Driver.
// peekLookup selects Peek (no promotion) instead of Get on lookup.
type lruDriver struct {
	cache      *lru.Cache[int64, int64]
	peekLookup bool
}

func newLRUDriver(peekLookup bool) func() quintconnect.Driver {
	return func() quintconnect.Driver {
		return &lruDriver{peekLookup: peekLookup}
	}
}

func (d *lruDriver) Step(action string, picks map[string]quintconnect.Value) error {
	switch action {
	case "init":
		c, err := lru.New[int64, int64](2)
		if err != nil {
			return err
		}
		d.cache = c
		return nil
	case "insert":
		key, err := picks["key"].AsInt64()
		if err != nil {
			return err
		}
		d.cache.Add(key, key)
		return nil
	case "lookup":
		key, err := picks["key"].AsInt64()
		if err != nil {
			return err
		}
		if d.peekLookup {
			d.cache.Peek(key)
		} else {
			d.cache.Get(key)
		}
		return nil
	default:
		return fmt.Errorf("unknown action %q", action)
	}
}

func (d *lruDriver) Observe() (map[string]quintconnect.Value, error) {
	var keys []int64
	if d.cache != nil {
		keys = d.cache.Keys()
	}
	vals := make([]quintconnect.Value, len(keys))
	for i, k := range keys {
		vals[i] = quintconnect.Int64(k)
	}
	return map[string]quintconnect.Value{"order": quintconnect.List(vals...)}, nil
}

func TestLRUReplay(t *testing.T) {
	raw, err := os.ReadFile("testdata/lru_0.itf.json")
	if err != nil {
		t.Fatal(err)
	}
	corpus := [][]byte{raw}
	cfg := quintconnect.Config{Observe: []string{"order"}}

	if err := quintconnect.Replay(corpus, newLRUDriver(false), cfg); err != nil {
		t.Fatalf("healthy replay: %v", err)
	}

	err = quintconnect.Replay(corpus, newLRUDriver(true), cfg)
	var mismatch *quintconnect.MismatchError
	if !errors.As(err, &mismatch) {
		t.Fatalf("faulty replay: got %v, want *quintconnect.MismatchError", err)
	}
	if mismatch.Step != 3 || mismatch.Field != "order" {
		t.Fatalf("faulty replay: got step %d field %q, want step 3 field order", mismatch.Step, mismatch.Field)
	}

	// Same five operations on fresh library instances (init is not one of them).
	// insert 1, insert 2, lookup 1, insert 3, insert 1.
	healthy := runLRUOps(false)
	faulty := runLRUOps(true)
	logFirstMismatch(t, healthy, faulty)

	if !slices.Equal(healthy[3], []int64{1, 3}) || !slices.Equal(faulty[3], []int64{2, 3}) {
		t.Fatalf("step 4 eviction: healthy %v faulty %v, want [1 3] vs [2 3]", healthy[3], faulty[3])
	}
	if !slices.Equal(healthy[4], faulty[4]) || !slices.Equal(healthy[4], []int64{3, 1}) {
		t.Fatalf("final keys: healthy %v faulty %v, want [3 1]", healthy[4], faulty[4])
	}
}

func runLRUOps(peekLookup bool) [][]int64 {
	c, err := lru.New[int64, int64](2)
	if err != nil {
		panic(err)
	}
	type op struct {
		action string
		key    int64
	}
	ops := []op{
		{"insert", 1},
		{"insert", 2},
		{"lookup", 1},
		{"insert", 3},
		{"insert", 1},
	}
	hist := make([][]int64, 0, len(ops))
	for _, op := range ops {
		switch op.action {
		case "insert":
			c.Add(op.key, op.key)
		case "lookup":
			if peekLookup {
				c.Peek(op.key)
			} else {
				c.Get(op.key)
			}
		}
		hist = append(hist, append([]int64(nil), c.Keys()...))
	}
	return hist
}

func logFirstMismatch(t *testing.T, healthy, faulty [][]int64) {
	t.Helper()
	n := len(healthy)
	if len(faulty) < n {
		n = len(faulty)
	}
	for i := 0; i < n; i++ {
		if !slices.Equal(healthy[i], faulty[i]) {
			t.Logf("first mismatch at step %d: healthy %v faulty %v", i+1, healthy[i], faulty[i])
			t.Logf("healthy history: %v", healthy)
			t.Logf("faulty history: %v", faulty)
			return
		}
	}
	t.Logf("histories equal: %v", healthy)
}
