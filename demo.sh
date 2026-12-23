#!/bin/sh
# Run from the project root after building the CLI. No cluster is contacted.
set -eu
cli=./bin/flux-fire-drill
mkdir -p reports
set -- --eso flux-system/external-secrets --seed ClusterSecretStore/demo-vault
expect() {
    want=$1
    shift
    actual=0
    "$cli" analyze "$@" || actual=$?
    if [ "$actual" != "$want" ]; then
        printf 'Expected exit %s, received %s\n' "$want" "$actual" >&2
        exit 1
    fi
}

printf '\n1. Cold start with a working secret store\n\n'
expect 2 "$@" examples/deadlock.yaml
expect 2 "$@" --format html examples/deadlock.yaml > reports/deadlock.html
printf '\n2. Same inventory with an independently supplied registry credential\n\n'
expect 0 "$@" --seed Secret/flux-system/registry-auth examples/deadlock.yaml
expect 0 "$@" --seed Secret/flux-system/registry-auth --format html examples/deadlock.yaml > reports/seeded.html
printf '\nOpen reports/deadlock.html and reports/seeded.html to compare the two models.\n'

printf '\n3. Same declarations, two delivery orders\n\n'
expect 2 --config examples/fire-drill.yaml --format json examples/bootstrap.yaml > reports/cold.json
expect 2 --config examples/fire-drill.yaml --format html examples/bootstrap.yaml > reports/cold.html
expect 2 --config examples/fire-drill.yaml --format runbook examples/bootstrap.yaml > reports/recovery.md
expect 3 --config examples/preapplied.yaml --format json examples/bootstrap.yaml > reports/preapplied.json
actual=0
"$cli" compare reports/preapplied.json reports/cold.json || actual=$?
test "$actual" = 2
printf '\nOpen reports/cold.html for the delivery loop and reports/recovery.md for the checklist.\n'
