package conformance

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/senna-lang/quint-connect-go"
)

type expectedFile struct {
	Drivers map[string]json.RawMessage `json:"drivers"`
	Runs    []runSpec                  `json:"runs"`
}

type runSpec struct {
	Fixture   string `json:"fixture"`
	QuintMode string `json:"quint_mode"`
	Extract   string `json:"extract"`
}

func TestExpectedOutcomes(t *testing.T) {
	raw, err := os.ReadFile("expected.json")
	if err != nil {
		t.Fatal(err)
	}
	var exp expectedFile
	if err := json.Unmarshal(raw, &exp); err != nil {
		t.Fatal(err)
	}
	if len(exp.Runs) == 0 || len(exp.Drivers) == 0 {
		t.Fatal("expected.json has no runs or drivers")
	}
	for _, run := range exp.Runs {
		fixture, err := os.ReadFile(filepath.Join("traces", run.Fixture))
		if err != nil {
			t.Fatal(err)
		}
		if len(fixture) == 0 {
			t.Fatalf("%s is empty", run.Fixture)
		}
		mbt := run.Extract == "mbt"
		for name, outcome := range exp.Drivers {
			mode, err := ParseMode(name)
			if err != nil {
				t.Fatal(err)
			}
			err = quintconnect.Replay([][]byte{fixture}, func() quintconnect.Driver {
				return New(mode, mbt)
			}, Config(mbt))
			got := outcomeLine(err)
			want := outcomeLineFromJSON(t, outcome)
			if got != want {
				t.Errorf("%s %s %s: got %s, want %s (%v)", run.Fixture, run.Extract, name, got, want, err)
			}
		}
	}
}

func outcomeLine(err error) string {
	if err == nil {
		return "pass"
	}
	var mismatch *quintconnect.MismatchError
	if errors.As(err, &mismatch) {
		return "mismatch " + itoa(mismatch.Step)
	}
	return "error"
}

func outcomeLineFromJSON(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		if text != "pass" {
			t.Fatalf("outcome %s", text)
		}
		return "pass"
	}
	var obj struct {
		Step int `json:"first_mismatch_step"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	return "mismatch " + itoa(obj.Step)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
