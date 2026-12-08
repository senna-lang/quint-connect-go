package example

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/senna-lang/quint-connect-go"
	"github.com/senna-lang/quint-connect-go/mbt"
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

// QUINT_MBT_FIXTURE_ONLY=1 replays the saved trace and does not invoke Quint.
func TestSimulationTrace(t *testing.T) {
	mbt.Run(t, func() quintconnect.Driver {
		return &Counter{}
	}, mbt.Options{
		Model:       filepath.Join("..", "conformance", "counter.qnt"),
		Replay:      quintconnect.Config{Observe: []string{"count"}},
		Fixtures:    []string{filepath.Join("..", "conformance", "traces", "simulation_0.itf.json")},
		FixtureOnly: os.Getenv("QUINT_MBT_FIXTURE_ONLY") == "1",
		MaxSamples:  1,
		MaxSteps:    2,
	})
}
