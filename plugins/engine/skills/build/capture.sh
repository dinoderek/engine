#!/bin/sh
# Run from the worktree root, only for a requested local gate.
unset ENGINE_GATE_CAPTURE
if [ -n "${CI:-}" ] || ! grep -Fxq 'Engine capture: after gate' AGENTS.md 2>/dev/null; then
    exec "$@"
fi
id=$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')
if [ "${#id}" -ne 32 ]; then
    echo 'engine: cannot generate capture ID' >&2
    exec "$@"
fi
status=0
ENGINE_GATE_CAPTURE="$id" "$@" || status=$?
engine gate record --capture "$id" || echo 'engine: capture unavailable' >&2
exit "$status"
