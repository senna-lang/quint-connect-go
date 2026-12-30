// Package quintconnect replays Quint ITF traces against a Go implementation
// and checks, after init and every later step, that the state read from the
// implementation equals the state the Quint model recorded.
//
// Most tests call [github.com/senna-lang/quint-connect-go/mbt.Run], which
// generates traces with the Quint CLI and passes them to [Replay]. Call
// [Replay] directly when you already have ITF bytes.
//
// # Writing a driver
//
// A [Driver] is the adapter between one trace and your implementation.
// Replay builds a fresh driver for every trace and, for each state in order,
// calls Step with the recorded action and then Observe.
//
//   - Step(action, picks): switch on the Quint action name. The first state
//     carries the init action (usually "init"); reset the implementation
//     there. Call the implementation's real API with the values in picks.
//     picks holds the nondet values Quint recorded: Some is unwrapped and
//     None is omitted, so check presence with the comma-ok form. Never draw a
//     new random value or recompute the choice; the point is to replay the
//     model's inputs exactly. Return an error for an unknown action name
//     instead of ignoring it.
//   - Observe(): return one [Value] per name in [Config.Observe], built from
//     the implementation's actual state or side effects (getters, recorded
//     calls, outputs). Do not keep a shadow copy of the model in the driver
//     and do not copy expected values from the trace: either makes the test
//     pass without checking the implementation.
//
// Observe names are Quint state variables (or fields of the record at
// [Config.StatePath]). Observe every variable the property under test depends
// on; a variable left out of Config.Observe is never compared, so a bug that
// only shows there passes. Build values with [Int64], [Integer], [String],
// [Bool], [List], [Tuple], [Set], [Map], and [Record]; read picks with
// [Value.AsInt64], [Value.AsInteger], [Value.AsString], [Value.AsBool], and
// [Value.Field]. The shape must match the Quint type: a Quint Set is a [Set],
// not a [List], and they never compare equal.
//
// Example driver for a counter whose step action adds a recorded n:
//
//	type Counter struct{ c *counter.Counter }
//
//	func (d *Counter) Step(action string, picks map[string]quintconnect.Value) error {
//		switch action {
//		case "init":
//			d.c = counter.New()
//		case "step":
//			n, ok := picks["n"]
//			if !ok {
//				return errors.New("missing recorded pick n")
//			}
//			v, err := n.AsInt64()
//			if err != nil {
//				return err
//			}
//			d.c.Add(v)
//		default:
//			return fmt.Errorf("unknown action %q", action)
//		}
//		return nil
//	}
//
//	func (d *Counter) Observe() (map[string]quintconnect.Value, error) {
//		return map[string]quintconnect.Value{"count": quintconnect.Int64(d.c.Value())}, nil
//	}
//
// # Model requirements
//
// Every disjunct of the model's step action must be a named action: an
// anonymous all { ... } inside any { ... } records no action name and fails
// with [ErrAnonymousAction]. quint run --mbt records the action in
// mbt::actionTaken and mbt::nondetPicks, which Replay reads by default.
// quint test does not; a model replayed from quint test must record the
// action itself as a sum type, and [Config.ActionPath] must point to it.
//
// # Reading failures
//
// [*MismatchError] reports the first differing step (0 is init), the field,
// and both values. Step i is the state after the i-th recorded action, so look
// at what the driver's Step did for that action, then at whether Observe reads
// the right state. [*MissingObservationError] means one side lacks a field in
// Config.Observe: on the driver side, Observe must return every configured
// name; on the trace side, the name is not a state variable at
// Config.StatePath. Neither is a pass.
//
// A nil error means the recorded steps matched for the observed fields. It is
// not proof of equivalence for inputs the traces did not cover.
//
// Complete examples: example/counter_test.go (counter) and example/lru_test.go
// (hashicorp/golang-lru) in this module's repository.
package quintconnect
