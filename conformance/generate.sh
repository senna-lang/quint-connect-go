#!/bin/sh
# Regenerate the committed corpus with the pinned Quint CLI.
# Run from anywhere. Writes traces next to this script.
# #meta.timestamp and #meta.description change on each run; states do not,
# for the seed and bounds below, on Quint 0.34.0's default rust backend.
set -eu
cd "$(dirname "$0")"
mkdir -p traces

quint test counter.qnt \
  --match '^namedTest$' \
  --seed 1 \
  --max-samples 1 \
  --out-itf 'traces/named-test_{seq}.itf.json' \
  --verbosity 0

quint run counter.qnt \
  --mbt \
  --seed 1 \
  --max-samples 1 \
  --n-traces 1 \
  --max-steps 2 \
  --init init \
  --step step \
  --out-itf 'traces/simulation_{seq}.itf.json' \
  --verbosity 0
