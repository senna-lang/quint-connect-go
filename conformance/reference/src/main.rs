// Drives the official quint-connect 0.1.2 runner. This file does not compare
// states. quint_connect::runner::run_test does, after a PATH shim named quint
// has written the committed fixture bytes to the runner's --out-itf directory.
//
// Build with QUINT_VERBOSE=1 so the official runner's own log includes
// `[Step N]` (option_env! in quint-connect). The comparison command reads
// that log; it does not reimplement the check.

use quint_connect::runner::{self, RunConfig, TestConfig};
use quint_connect::{Config, Driver, State, Step};
use serde::Deserialize;
use std::env;
use std::process::ExitCode;

#[derive(Clone, Copy, PartialEq)]
enum Mode {
    Healthy,
    BrokenInit,
    BrokenSecondAdd,
}

#[derive(Debug, PartialEq, Deserialize)]
struct Obs {
    count: i64,
}

struct ActCounter {
    mode: Mode,
    count: i64,
    adds: u32,
}

struct MbtCounter {
    mode: Mode,
    count: i64,
    adds: u32,
}

fn apply(mode: Mode, count: &mut i64, adds: &mut u32, init: bool, n: i64) {
    if init {
        *adds = 0;
        *count = if mode == Mode::BrokenInit { 1 } else { 0 };
        return;
    }
    *adds += 1;
    let mut delta = n;
    if mode == Mode::BrokenSecondAdd && *adds == 2 {
        delta += 1;
    }
    *count += delta;
}

impl State<ActCounter> for Obs {
    fn from_driver(driver: &ActCounter) -> quint_connect::Result<Self> {
        Ok(Obs {
            count: driver.count,
        })
    }
}

impl State<MbtCounter> for Obs {
    fn from_driver(driver: &MbtCounter) -> quint_connect::Result<Self> {
        Ok(Obs {
            count: driver.count,
        })
    }
}

impl Driver for ActCounter {
    type State = Obs;

    fn config() -> Config {
        Config {
            state: &[],
            nondet: &["act"],
        }
    }

    fn step(&mut self, step: &Step) -> quint_connect::Result {
        quint_connect::switch!(step {
            Init => apply(self.mode, &mut self.count, &mut self.adds, true, 0),
            Add(n: i64) => apply(self.mode, &mut self.count, &mut self.adds, false, n),
        })
    }
}

impl Driver for MbtCounter {
    type State = Obs;

    fn step(&mut self, step: &Step) -> quint_connect::Result {
        quint_connect::switch!(step {
            init => apply(self.mode, &mut self.count, &mut self.adds, true, 0),
            step(n: i64) => apply(self.mode, &mut self.count, &mut self.adds, false, n),
        })
    }
}

fn mode_from_env() -> Mode {
    match env::var("QCG_DRIVER").as_deref() {
        Ok("healthy") => Mode::Healthy,
        Ok("broken-init") => Mode::BrokenInit,
        Ok("broken-second-add") => Mode::BrokenSecondAdd,
        other => {
            eprintln!("QCG_DRIVER must be healthy, broken-init, or broken-second-add, got {other:?}");
            std::process::exit(2);
        }
    }
}

fn main() -> ExitCode {
    let mode = mode_from_env();
    let spec = env::var("QCG_SPEC").unwrap_or_else(|_| "conformance/counter.qnt".into());
    let quint_mode = env::var("QCG_MODE").unwrap_or_else(|_| "run".into());
    let extract = env::var("QCG_EXTRACT").unwrap_or_else(|_| "act".into());
    let test_name = match quint_mode.as_str() {
        "test" => "namedTest",
        _ => "simulation",
    };

    let failed = match extract.as_str() {
        "act" => run(ActCounter { mode, count: 0, adds: 0 }, &spec, &quint_mode, test_name),
        "mbt" => run(MbtCounter { mode, count: 0, adds: 0 }, &spec, &quint_mode, test_name),
        other => {
            eprintln!("QCG_EXTRACT must be act or mbt, got {other}");
            return ExitCode::from(2);
        }
    };
    if let Err(err) = failed {
        eprintln!("{err}");
        return ExitCode::from(1);
    }
    ExitCode::SUCCESS
}

fn run<D: Driver>(driver: D, spec: &str, quint_mode: &str, test_name: &str) -> anyhow::Result<()> {
    match quint_mode {
        "test" => runner::run_test(
            driver,
            runner::Config {
                test_name: test_name.to_string(),
                gen_config: TestConfig {
                    spec: spec.to_string(),
                    main: None,
                    test: "namedTest".into(),
                    max_samples: Some(1),
                    seed: "1".into(),
                },
            },
        ),
        _ => runner::run_test(
            driver,
            runner::Config {
                test_name: test_name.to_string(),
                gen_config: RunConfig {
                    spec: spec.to_string(),
                    main: None,
                    init: Some("init".into()),
                    step: Some("step".into()),
                    max_samples: Some(1),
                    max_steps: Some(2),
                    seed: "1".into(),
                },
            },
        ),
    }
}
