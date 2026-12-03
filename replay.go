package quintconnect

import (
	"errors"
	"fmt"
)

var (
	// ErrEmptyCorpus is returned when the caller passes no traces, a blank
	// trace, or a trace with no states. An empty corpus is not a pass.
	ErrEmptyCorpus = errors.New("quintconnect: empty trace corpus")

	// ErrMissingField is returned when a trace is missing a field required to
	// take a step, such as states, mbt::actionTaken, or mbt::nondetPicks.
	ErrMissingField = errors.New("quintconnect: missing required field")

	// ErrMissingObservation is returned when a required observation is absent
	// from the trace or from the driver after a step. Either side failing to
	// produce it is not a pass.
	ErrMissingObservation = errors.New("quintconnect: missing observation")

	// ErrUnsupportedType is returned for ITF values this replayer does not
	// preserve exactly, including JSON null, non-integer numbers,
	// #unserializable, and a map that binds one key to two different values.
	ErrUnsupportedType = errors.New("quintconnect: unsupported type")

	// ErrAnonymousAction is returned when mbt::actionTaken is empty. Quint
	// Connect refuses anonymous actions; so does this replayer.
	ErrAnonymousAction = errors.New("quintconnect: anonymous action")
)

// Config selects the observation fields and where the trace records the action.
//
// Observe is required. An empty list is rejected so a replay cannot succeed by
// checking nothing.
//
// ActionPath empty means the trace is official MBT ITF: each state carries
// mbt::actionTaken and mbt::nondetPicks. A non-empty path addresses a sum-type
// record whose tag is the action name and whose value is either an empty tuple
// or a record of recorded picks. That is the form quint test can emit when the
// specification records the action itself, and the form quint-connect reads
// when Driver::config sets nondet.
//
// StatePath addresses the record that holds Observe. Empty means the state
// record itself, after mbt::actionTaken and mbt::nondetPicks are removed.
type Config struct {
	Observe    []string
	StatePath  []string
	ActionPath []string
}

// Driver applies one recorded step and reports the required observations.
// Replay constructs a new driver for every trace.
type Driver interface {
	// Step applies action using picks. picks contains only recorded choices
	// that were actually taken: Quint None entries are omitted, and Some
	// entries are unwrapped. The driver must use these values and must not
	// draw the choice again.
	Step(action string, picks map[string]Value) error

	// Observe returns the fields named by Config.Observe after Step. A missing
	// field is a driver-side missing observation.
	Observe() (map[string]Value, error)
}

// MismatchError is the first step at which a required observation differed.
// Step is the 0-based index of the state in that trace, matching quint-connect.
type MismatchError struct {
	Trace int
	Step  int
	Field string
	Spec  string
	Impl  string
}

func (e *MismatchError) Error() string {
	return fmt.Sprintf("first mismatch at step %d (trace %d, field %s): specification %s, implementation %s", e.Step, e.Trace, e.Field, e.Spec, e.Impl)
}

// MissingObservationError is a required observation absent from one side.
type MissingObservationError struct {
	Side  string
	Field string
	Step  int
	Trace int
}

func (e *MissingObservationError) Error() string {
	return fmt.Sprintf("missing observation %q on the %s side at trace %d step %d", e.Field, e.Side, e.Trace, e.Step)
}

func (e *MissingObservationError) Unwrap() error { return ErrMissingObservation }

// Replay runs each trace in corpus against a fresh driver.
//
// corpus holds the raw ITF bytes of one trace per element, the same bytes
// quint wrote. After init and every later step, every field in cfg.Observe
// must be present on both sides and compare equal as exact ITF values.
// The first difference is a *MismatchError. A missing observation, an empty
// corpus, or an unsupported value is an error, not a pass.
func Replay(corpus [][]byte, newDriver func() Driver, cfg Config) error {
	if len(corpus) == 0 {
		return ErrEmptyCorpus
	}
	if newDriver == nil {
		return fmt.Errorf("quintconnect: nil driver constructor")
	}
	if len(cfg.Observe) == 0 {
		return fmt.Errorf("%w: no observation fields configured", ErrMissingObservation)
	}
	for _, name := range cfg.Observe {
		if name == "" {
			return fmt.Errorf("%w: empty observation name", ErrMissingObservation)
		}
	}

	traces := make([][]Value, len(corpus))
	for i, raw := range corpus {
		states, err := parseTrace(raw)
		if err != nil {
			return fmt.Errorf("trace %d: %w", i, err)
		}
		traces[i] = states
	}

	for ti, states := range traces {
		driver := newDriver()
		if driver == nil {
			return fmt.Errorf("quintconnect: nil driver for trace %d", ti)
		}
		for si, state := range states {
			action, picks, err := extractStep(state, cfg)
			if err != nil {
				return fmt.Errorf("trace %d step %d: %w", ti, si, err)
			}
			if err := driver.Step(action, picks); err != nil {
				return fmt.Errorf("trace %d step %d: %w", ti, si, err)
			}
			spec, err := observeSpec(state, cfg, ti, si)
			if err != nil {
				return err
			}
			impl, err := driver.Observe()
			if err != nil {
				return fmt.Errorf("trace %d step %d: driver observation: %w", ti, si, err)
			}
			for _, name := range cfg.Observe {
				got, ok := impl[name]
				if !ok {
					return &MissingObservationError{Side: "driver", Field: name, Step: si, Trace: ti}
				}
				want := spec[name]
				if !want.Equal(got) {
					return &MismatchError{
						Trace: ti,
						Step:  si,
						Field: name,
						Spec:  want.String(),
						Impl:  got.String(),
					}
				}
			}
		}
	}
	return nil
}

func observeSpec(state Value, cfg Config, trace, step int) (map[string]Value, error) {
	cur := dropMBT(state)
	for _, seg := range cfg.StatePath {
		next, ok := cur.Field(seg)
		if !ok || next.kind != kindRecord {
			return nil, &MissingObservationError{Side: "trace", Field: seg, Step: step, Trace: trace}
		}
		cur = next
	}
	out := make(map[string]Value, len(cfg.Observe))
	for _, name := range cfg.Observe {
		v, ok := cur.Field(name)
		if !ok {
			return nil, &MissingObservationError{Side: "trace", Field: name, Step: step, Trace: trace}
		}
		out[name] = v
	}
	return out, nil
}

func dropMBT(v Value) Value {
	if v.kind != kindRecord {
		return v
	}
	rec := make(map[string]Value, len(v.rec))
	for k, fv := range v.rec {
		if k == "mbt::actionTaken" || k == "mbt::nondetPicks" {
			continue
		}
		rec[k] = fv
	}
	return Value{kind: kindRecord, rec: rec}
}

func extractStep(state Value, cfg Config) (string, map[string]Value, error) {
	if len(cfg.ActionPath) == 0 {
		return extractMBT(state)
	}
	cur := state
	for _, seg := range cfg.ActionPath {
		next, ok := cur.Field(seg)
		if !ok {
			return "", nil, fmt.Errorf("%w: %s", ErrMissingField, seg)
		}
		cur = next
	}
	if cur.kind != kindRecord {
		return "", nil, fmt.Errorf("%w: action path", ErrMissingField)
	}
	tag, ok := cur.Field("tag")
	if !ok || tag.kind != kindString {
		return "", nil, fmt.Errorf("%w: action tag", ErrMissingField)
	}
	if tag.s == "" {
		return "", nil, ErrAnonymousAction
	}
	val, ok := cur.Field("value")
	if !ok {
		return "", nil, fmt.Errorf("%w: action value", ErrMissingField)
	}
	picks, err := picksFromVariant(val)
	if err != nil {
		return "", nil, err
	}
	return tag.s, picks, nil
}

func picksFromVariant(val Value) (map[string]Value, error) {
	if val.kind == kindTuple && len(val.elems) == 0 {
		return map[string]Value{}, nil
	}
	if val.kind != kindRecord {
		return nil, fmt.Errorf("%w: action value", ErrMissingField)
	}
	return unwrapPicks(val), nil
}

func extractMBT(state Value) (string, map[string]Value, error) {
	action, ok := state.Field("mbt::actionTaken")
	if !ok || action.kind != kindString {
		return "", nil, fmt.Errorf("%w: mbt::actionTaken", ErrMissingField)
	}
	if action.s == "" {
		return "", nil, ErrAnonymousAction
	}
	picks, ok := state.Field("mbt::nondetPicks")
	if !ok || picks.kind != kindRecord {
		return "", nil, fmt.Errorf("%w: mbt::nondetPicks", ErrMissingField)
	}
	return action.s, unwrapPicks(picks), nil
}

func unwrapPicks(rec Value) map[string]Value {
	out := make(map[string]Value, len(rec.rec))
	for name, v := range rec.rec {
		kept, ok := intoOption(v)
		if !ok {
			continue
		}
		out[name] = copyValue(kept)
	}
	return out
}

// intoOption matches quint-connect: Some yields its value, None is absent,
// and any other value is itself.
func intoOption(v Value) (Value, bool) {
	if v.kind != kindRecord {
		return v, true
	}
	tag, ok := v.Field("tag")
	if !ok || tag.kind != kindString {
		return v, true
	}
	switch tag.s {
	case "Some":
		val, ok := v.Field("value")
		if !ok {
			return Value{}, false
		}
		return val, true
	case "None":
		return Value{}, false
	default:
		return v, true
	}
}
