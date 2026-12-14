# quint-connect-go

Check whether your Go implementation behaves as its [Quint](https://github.com/quint-co/quint) specification predicts. Replay calls your Go code with the inputs recorded by Quint and compares the state or side effects you read from that code with the model’s expected values after each step, including initialization.

The Go 1.26 library uses only the standard library. The `mbt` test helper generates [ITF](https://apalache-mc.org/docs/adr/015adr-trace.html) traces with the Quint CLI and replays them from `go test`. Rust is not required.

If you are a coding agent, run `go doc github.com/senna-lang/quint-connect-go` and `go doc github.com/senna-lang/quint-connect-go/mbt` before writing a driver or debugging a replay failure. The package documentation matches the version in `go.mod` and covers driver rules, model requirements, and how to read errors.

For example, the [Quint counter trace](conformance/traces/simulation_0.itf.json) records two additions of `2`: the expected counts are `0 → 2 → 4`. The [Go counter](conformance/driver.go) passes when it applies both additions correctly. If it adds one too many on the second addition, replay reports the first difference at step 2: Quint expects `4`; Go reports `5`. Omitting the required `count` is an error, not a pass.

The [reference check](#reference-comparison) runs the same counter fixtures through Go and the official [Rust runner](https://github.com/quint-co/quint-connect). Across nine configurations, both passed the healthy driver and identified the same first failing step for each deliberately broken driver. A pass covers only the recorded steps and the fields your adapter reads from the implementation; it is not proof of equivalence for all inputs.

## Install

From an existing Go 1.26+ module:

```sh
go get github.com/senna-lang/quint-connect-go@latest
```

## Usage

Write a test driver with two methods:

- `Step(action, picks)` calls your Go implementation using the **recorded** inputs. For example, the [counter driver](example/counter_test.go) resets on `init` and adds the recorded `n` on `step`; it does not choose a new `n`.
- `Observe()` reads the implementation's **actual** state or side effects. The counter returns its current value under `"count"`, the model variable the test checks.

In your Go test, pass the current `.qnt` model and a fresh driver factory to `mbt.Run`. `Counter` is the driver described above.

```go
import (
    "testing"

    "github.com/senna-lang/quint-connect-go"
    "github.com/senna-lang/quint-connect-go/mbt"
)

func TestCounter(t *testing.T) {
    mbt.Run(t, func() quintconnect.Driver { return &Counter{} }, mbt.Options{
        Model:    "testdata/counter.qnt",
        Replay:   quintconnect.Config{Observe: []string{"count"}},
        Fixtures: []string{"testdata/counter_0.itf.json"}, // optional regression trace
    })
}
```

Install the default Quint version and run the test:

```sh
npm install -g @informalsystems/quint@0.34.0
go test -count=1 .
```

The helper runs `quint run --mbt` on the current model with the Rust backend, one thread, at most 10 samples and 20 steps, and one output trace. Override the bounds with `MaxSamples`, `MaxSteps`, or `Traces`. To use a different Quint release, install it and set `Options.QuintVersion` to its exact version. Missing or wrong-version Quint, generation errors, and generation with no output fail the test rather than falling back to fixtures.

The helper picks the seed in this order: a nonempty `Options.Seed`, a nonempty `QUINT_SEED`, then a fresh random seed. It logs the exact seed passed to Quint as a quoted Go string before running the CLI. Failed tests show it automatically; use `-v` to see it on success. On rerun, set `QUINT_SEED` to the decoded string (or set `Options.Seed` if the test specifies one). Reproducing the same traces also requires the same model, Quint version, backend, and generation settings.

Generated ITF is deleted when the test finishes by default. Set `Options.OutputDir` (for example, `"artifacts/mbt"`) to keep it after both passing and failing replays. Choose a directory you control and do not include Quint's reserved `{seq}` marker in the path. The helper logs the path to a new batch directory under that directory and replays only that batch plus the explicitly configured `Fixtures`. It never updates saved fixtures. To replay a retained batch without regenerating it, pass its ITF files as `Fixtures` in fixture-only mode.

Use `go test -count=1` whenever traces must be regenerated: otherwise Go can reuse a successful test result. Set a seed explicitly if you want reproducible sampling in CI.

For offline use or to reproduce a saved trace, set `FixtureOnly: true` and provide `Fixtures`. This mode ignores the model and generation settings and does not need Quint on `PATH`. The [complete counter example](example/counter_test.go) selects this mode with `QUINT_MBT_FIXTURE_ONLY=1`; your tests can choose it directly in `Options`.

## Try the example

From this repository's root:

```sh
(cd example && go test -count=1 -run '^TestSimulationTrace$' -v .)
(cd example && QUINT_MBT_FIXTURE_ONLY=1 go test -count=1 -run '^TestSimulationTrace$' -v .)
```

Replay checks `count` after init and every operation. A `*MismatchError` identifies the first differing step (starting at zero); a missing required value is an error, not a pass. To see a mismatch, change `c.n += n` to `c.n += n + 1` in `example/counter_test.go` and rerun.

## Scope

In:

- One fresh driver per trace.
- Recorded `nondet` picks. `Some` is unwrapped and `None` is omitted. The driver must not draw the choice again.
- Required observations after init and every later step. A missing observation on either side is a failure, not a pass.
- Empty corpus, blank input, and a trace with no states are failures.
- Unsupported values (`null`, non-integer JSON numbers, `#unserializable`, unknown `#` tags, and a map key bound to two values) are failures.
- Integers stay exact, including values that do not fit in `int64`. JSON numbers are not read as `float64`. Bool, string, list, tuple, set, map, and record are preserved and stay distinct. See Values.
- Duplicate JSON object keys keep the last value, the same rule as `encoding/json`. A second top-level JSON value is rejected.
- `#meta` is omitted. Its contents are not an ITF value and are not checked as one. A `#meta` key still counts when an object is classified as a tagged value.
- Every other field of a state is validated, including fields that are not observed. A malformed later trace fails before any action. Within a step, the recorded action is applied before observations are read.

Out:

- Generating traces inside `Replay`. Use the `mbt` helper to invoke the Quint CLI, or supply ITF bytes directly.
- Reimplementing Quint, Apalache, or TLC.
- A Rust toolchain for library users. The reference command below is optional and local.
- A finite-trace pass as proof of global equivalence.

`quint test` does not emit `mbt::actionTaken` or `mbt::nondetPicks`. `quint run --mbt` does. A specification that must drive both records the action as a sum type; set `Config.ActionPath` to that variable. That is the same path quint-connect reads when `Driver::config` sets `nondet`. Leave `ActionPath` empty to read the MBT variables.

## Values

Scoped to the ITF forms Quint traces use for finite values. Not a Quint interpreter, and not a trace-envelope codec. `#meta` is trace metadata and is omitted from the value. A variant is a record with `tag` and `value`.

Supported: bool, string, exact integer, list, tuple, set, map, record.

Not supported, and a replay failure: `null`, non-integer JSON numbers (`1.5`, `1e2`), `#unserializable`, unknown `#` tags, and a `#map` that binds one key to two different values.

`Int64`, `Integer`, `String`, and `Bool` build scalars. `AsInteger`, `AsInt64`, `AsString`, and `AsBool` read them. `List`, `Tuple`, `Set`, `Map`, and `Record` build collections. `Field` reads a record field. `UnmarshalJSON` and `MarshalJSON` decode and encode one value.

Integers are exact. JSON numbers are not read as `float64`. `#bigint` strings are kept in full. `MarshalJSON` always writes `{"#bigint":"<decimal>"}`, never a JSON number. A JSON integer literal and the same `#bigint` compare equal.

List, tuple, set, map, and record stay distinct after a round trip. Sets and maps compare and marshal without regard to input order. A repeated set element is one element. A repeated map key with the same value is one entry. Conflicting map values are an error, not a silent first-wins or last-wins. quint-connect's `itf` crate last-wins on conflicting keys; this library does not, because a silent choice would hide an ambiguous observation. Build observations from driver state. Copying the trace's expected JSON into `Observe` does not test the implementation.


## Corpus

`conformance/counter.qnt` is the shared specification. `conformance/traces/` holds two traces written by the installed Quint **0.34.0** (default rust backend, evaluator v0.8.0 bundled with that release):

| file | command |
| --- | --- |
| `traces/named-test_0.itf.json` | `quint test counter.qnt --match '^namedTest$' --seed 1 --max-samples 1 --out-itf traces/named-test_{seq}.itf.json --verbosity 0` |
| `traces/simulation_0.itf.json` | `quint run counter.qnt --mbt --seed 1 --max-samples 1 --n-traces 1 --max-steps 2 --init init --step step --out-itf traces/simulation_{seq}.itf.json --verbosity 0` |

Run them from `conformance/`, or run `conformance/generate.sh`. `#meta.timestamp` and `#meta.description` change when the commands are repeated. For this seed and these bounds the states do not. Seed `1` records pick `n = 2` on both adds, so the states are `count = 0, 2, 4`.

`conformance/expected.json` is the language-independent outcome for three drivers, on both traces via the `act` sum type and on the simulation trace via `mbt::` variables:

| driver | contract | outcome |
| --- | --- | --- |
| `healthy` | Init stores 0; each Add adds recorded `n` | pass |
| `broken-init` | Init stores 1 | first mismatch step 0 |
| `broken-second-add` | the second Add adds `n+1` | first mismatch step 2 |

## Real Go package: an LRU cache

The [LRU example](example/lru_test.go) replays a [Quint model](example/testdata/lru.qnt) against [HashiCorp's `golang-lru` v2.0.7](https://github.com/hashicorp/golang-lru/tree/v2.0.7). The adapter observes the ordered keys from `Cache.Keys()` after each operation.

The normal adapter passes. An adapter that accidentally calls `Peek` instead of `Get` returns the same cached item but does not promote it. Replay detects the wrong order at step 3, before the next insertion evicts the wrong key. Both caches finish with the same order (`[3, 1]`), so comparing only the final state would miss the bug.

```sh
(cd example && go test -run '^TestLRUReplay$' -count=1 -v .)
```

The test uses the committed trace; no Quint installation is needed to run it. To regenerate the trace with Quint 0.34.0:

```sh
cd example
quint run testdata/lru.qnt --mbt --seed 1 --max-samples 1 --n-traces 1 \
  --max-steps 5 --out-itf 'testdata/lru_{seq}.itf.json' --verbosity 0
```

## Reference comparison

`scripts/compare-reference` builds quint-connect at the pinned revision and calls `quint_connect::runner::run_test`. A `quint` shim on `PATH` copies the fixture into the runner's `--out-itf` directory. The official runner parses those bytes and compares state. This repository does not contain a second Rust state checker.

The script always runs `cargo build --locked --release` with `QUINT_VERBOSE=1`. It does not skip the build because `target/` already contains a binary or a stamp. Cargo's incremental compilation still applies, so a source or pin change is rebuilt. `--locked` refuses a missing or stale `conformance/reference/Cargo.lock`. That lockfile is tracked; a clean checkout resolves the same pin. `QUINT_VERBOSE` is compile-time inside quint-connect (`option_env!`). The script exports it for every build. The reference crate's `build.rs` refuses to compile without it.

The script checks that the shim hashed the fixture, and that Go and the official runner both match `expected.json`. It needs Go, Rust, Cargo, Python 3, and network access the first time Cargo fetches the pin.

```sh
./scripts/compare-reference
```

Library users do not need Rust or this command. CI's `test` job runs `go test` on Go 1.26 and does not install Rust. A separate job runs this comparison with Rust and Python.

## Finite traces, not global equivalence

`Replay` checks the finite traces in the corpus, after init and every later step. A nil error means those steps matched. It does not mean the implementation is equivalent to the specification for every behavior. No finite trace set establishes global equivalence.
