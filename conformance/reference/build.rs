// quint-connect captures QUINT_VERBOSE with option_env! while it compiles.
// The comparison command reads `[Step N]` from that build. Refuse a build
// that would not produce the log the script parses.
fn main() {
    println!("cargo:rerun-if-env-changed=QUINT_VERBOSE");
    let verbose = std::env::var("QUINT_VERBOSE").unwrap_or_default();
    if verbose != "1" {
        panic!("QUINT_VERBOSE=1 is required (got {verbose:?}); scripts/compare-reference sets it");
    }
}
