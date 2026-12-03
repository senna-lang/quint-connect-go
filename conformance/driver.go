package conformance

import (
	"fmt"
	"math/big"

	"github.com/senna-lang/quint-connect-go"
)

// Mode is the shared driver contract in conformance/expected.json.
type Mode int

const (
	Healthy Mode = iota
	BrokenInit
	BrokenSecondAdd
)

// Counter is the implementation under test. mbt selects the action names
// quint run --mbt records (init, step). Otherwise the names are the act tags
// (Init, Add) present in both committed traces.
type Counter struct {
	mode     Mode
	mbt      bool
	count    *big.Int
	adds     int
	initName string
	addName  string
}

func New(mode Mode, mbt bool) *Counter {
	c := &Counter{mode: mode, mbt: mbt, count: big.NewInt(0)}
	if mbt {
		c.initName, c.addName = "init", "step"
	} else {
		c.initName, c.addName = "Init", "Add"
	}
	return c
}

func (c *Counter) Step(action string, picks map[string]quintconnect.Value) error {
	switch action {
	case c.initName:
		c.adds = 0
		if c.mode == BrokenInit {
			c.count = big.NewInt(1)
		} else {
			c.count = big.NewInt(0)
		}
		return nil
	case c.addName:
		n, ok := picks["n"]
		if !ok {
			return fmt.Errorf("missing recorded pick n")
		}
		i, ok := n.AsInteger()
		if !ok {
			return fmt.Errorf("recorded pick n is not an integer")
		}
		c.adds++
		delta := new(big.Int).Set(i)
		if c.mode == BrokenSecondAdd && c.adds == 2 {
			delta.Add(delta, big.NewInt(1))
		}
		c.count = new(big.Int).Add(c.count, delta)
		return nil
	default:
		return fmt.Errorf("unexpected action %s", action)
	}
}

func (c *Counter) Observe() (map[string]quintconnect.Value, error) {
	return map[string]quintconnect.Value{"count": quintconnect.Integer(c.count)}, nil
}

func Config(mbt bool) quintconnect.Config {
	cfg := quintconnect.Config{Observe: []string{"count"}}
	if !mbt {
		cfg.ActionPath = []string{"act"}
	}
	return cfg
}

func ParseMode(name string) (Mode, error) {
	switch name {
	case "healthy":
		return Healthy, nil
	case "broken-init":
		return BrokenInit, nil
	case "broken-second-add":
		return BrokenSecondAdd, nil
	default:
		return 0, fmt.Errorf("unknown driver %q", name)
	}
}
