#!/bin/sh
# Copyright (c) HashiCorp, Inc.
# SPDX-License-Identifier: MPL-2.0

# Runs one shard of the tests: test-shard.sh <shard> <shard count>.
#
# The provider package holds nearly every test, so it is compiled once and its
# tests are dealt out in turn, in name order: every test belongs to exactly one
# shard. The first shard also runs the other packages' tests.
#
# GO_TEST_TIMEOUT bounds the shard's tests (default 40m).
set -eu

shard="$1"
shard_count="$2"
timeout="${GO_TEST_TIMEOUT:-40m}"
if [ "${shard}" -lt 1 ] || [ "${shard}" -gt "${shard_count}" ]; then
  echo "test-shard: there is no shard ${shard} of ${shard_count}" >&2
  exit 2
fi

scratch="$(mktemp -d "${GOTMPDIR:-${TMPDIR:-/tmp}}/test-shard.XXXXXX")"
trap 'rm -rf "${scratch}"' EXIT

if [ "${shard}" -eq 1 ]; then
  # shellcheck disable=SC2046 # one argument per package
  go test -timeout "${timeout}" $(go list ./internal/... | grep -v '/internal/provider$')
fi

go test -c -o "${scratch}/provider.test" ./internal/provider
cd internal/provider
"${scratch}/provider.test" -test.list '.*' | grep '^Test' | LC_ALL=C sort > "${scratch}/all"
awk -v shard="${shard}" -v count="${shard_count}" '(NR - 1) % count == shard - 1' "${scratch}/all" > "${scratch}/selected"
if [ ! -s "${scratch}/selected" ]; then
  echo "test-shard: shard ${shard} of ${shard_count} selects no test" >&2
  exit 1
fi
echo "test-shard: shard ${shard} of ${shard_count} runs $(wc -l < "${scratch}/selected" | tr -d ' ') of $(wc -l < "${scratch}/all" | tr -d ' ') provider tests"

started="$(date +%s)"
"${scratch}/provider.test" -test.paniconexit0 -test.timeout "${timeout}" -test.run "^($(paste -s -d '|' "${scratch}/selected"))\$"
echo "test-shard: shard ${shard} of ${shard_count} took $(($(date +%s) - started)) seconds"
