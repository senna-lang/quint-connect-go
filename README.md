# quint-connect-go

Check whether your Go implementation behaves as its [Quint](https://github.com/quint-co/quint) specification predicts. Replay calls your Go code with the inputs recorded by Quint and compares the state or side effects you read from that code with the model’s expected values after each step, including initialization.

For example, the [counter driver](example/counter_test.go) adds the recorded `n` to its own counter and reports the resulting count. If the Go code adds one too many on the second addition, replay reports the first mismatch at step 2. If the driver omits the count, replay reports a missing observation instead of treating the step as a match.

The Go 1.26 library uses only the standard library. Generate [ITF](https://apalache-mc.org/docs/adr/015adr-trace.html) traces with the Quint CLI; replay them with `go test`. Rust is not required.

Compatibility with [quint-connect](https://github.com/quint-co/quint-connect) v0.1.2 (`3101ef653fe2a844657aabfb91374f7950980c24`) means the same fixture bytes, the same observation, and an equivalent driver produce the same pass or the same first mismatching step. It does not mean the same Rust types or macros.

## Quick start: from installation to a passing Go test

**1. Install the driver.** In an existing Go 1.26+ module, run `go get github.com/senna-lang/quint-connect-go@v0.1.1`. To try it in a fresh module instead:

```sh
mkdir quint-counter-demo && cd quint-counter-demo
go mod init example.com/quint-counter-demo
go get github.com/senna-lang/quint-connect-go@v0.1.1
```

**2. Get the counter example.** The [Quint model](conformance/counter.qnt) starts at zero and adds a nondeterministically chosen `n`. The [Go test](example/counter_test.go) decodes that recorded `n`, applies it to a separate Go counter, and reports the counter's actual value. Download both files and a trace generated from the model:

```sh
base=https://raw.githubusercontent.com/senna-lang/quint-connect-go/v0.1.1
mkdir -p example conformance/traces
curl -fsSL "$base/example/counter_test.go" -o example/counter_test.go
curl -fsSL "$base/conformance/counter.qnt" -o conformance/counter.qnt
curl -fsSL "$base/conformance/traces/simulation_0.itf.json" -o conformance/traces/simulation_0.itf.json
```

**3. Run the test.** No Quint CLI or Rust toolchain is needed to replay the saved trace:

```sh
go test ./example -run '^TestSimulationTrace$' -count=1 -v
```

Expect `PASS`: the Go counter matches the model after init and both additions. To see what a failure looks like, change `c.n += n` to `c.n += n + 1` in `example/counter_test.go` and rerun. The first addition fails at step 1: the model expects `2`, but Go reports `3`. Undo the change before continuing.

**4. Regenerate the trace when the model changes.** With Node.js and npm installed, run this from the demo module root, then rerun the Go test:

```sh
npx --yes --package=@informalsystems/quint@0.34.0 quint run conformance/counter.qnt \
  --mbt --seed 1 --max-samples 1 --n-traces 1 --max-steps 2 \
  --init init --step step --out-itf 'conformance/traces/simulation_{seq}.itf.json'
```

**Use your own implementation.** In the example's `Step`, replace the counter update with a call to your Go API using the recorded picks. In `Observe`, read the result from your implementation, not the expected value from the trace. Pass each trace file's bytes to `Replay`, supply a factory that creates a fresh driver per trace, and list the required model variables in `Config.Observe`. A `*MismatchError` gives the zero-based step of the first observed difference; a missing required value is a separate error.

## Replay latency

**About 10 µs per three-step replay** in the [counter benchmark](conformance/replay_bench_test.go) on an Apple M2. Each run decodes the [900-byte ITF trace](conformance/traces/simulation_0.itf.json), initializes a fresh Go counter, applies two additions using the recorded inputs, and checks the observed count after each operation. No replay result is cached.

The median was 9.90 µs across five benchmark runs with Go 1.26.0 (`darwin/arm64`, one logical CPU). This excludes file I/O and trace generation. Larger traces or more expensive Go operations have different costs. To measure your machine:

```sh
go test ./conformance -run='^$' -bench='^BenchmarkReplaySim$/^healthy$/^1$' -cpu=1 -benchtime=150ms -count=5 -benchmem
```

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

- Generating traces. Use the Quint CLI.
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
