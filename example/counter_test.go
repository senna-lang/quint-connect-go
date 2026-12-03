package example

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/senna-lang/quint-connect-go"
)

// Counter is a stand-in for a real implementation. It applies the action
// quint run --mbt recorded and reuses the recorded pick instead of drawing one.
type Counter struct {
	n int64
}

func (c *Counter) Step(action string, picks map[string]quintconnect.Value) error {
	switch action {
	case "init":
		c.n = 0
	case "step":
		pick, ok := picks["n"]
		if !ok {
			return errMissingPick
		}
		n, err := pick.AsInt64()
		if err != nil {
			return err
		}
		c.n += n
	default:
		return errUnknown
	}
	return nil
}

func (c *Counter) Observe() (map[string]quintconnect.Value, error) {
	return map[string]quintconnect.Value{"count": quintconnect.Int64(c.n)}, nil
}

var (
	errMissingPick = errString("missing recorded pick n")
	errUnknown     = errString("unknown action")
)

type errString string

func (e errString) Error() string { return string(e) }

func TestSimulationTrace(t *testing.T) {
	path := filepath.Join("..", "conformance", "traces", "simulation_0.itf.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	err = quintconnect.Replay([][]byte{raw}, func() quintconnect.Driver {
		return &Counter{}
	}, quintconnect.Config{Observe: []string{"count"}})
	if err != nil {
		t.Fatal(err)
	}
}
