#!/bin/sh
# Run from the worktree root, only for a requested local gate. A leading
# --full or --focused names the gate's stage and is not part of the gate.
unset ENGINE_GATE_CAPTURE
stage=gate
case "${1:-}" in
--full | --focused)
    stage=${1#--}
    shift
    ;;
esac
if [ -n "${CI:-}" ] || ! grep -Fxq 'Engine capture: after gate' AGENTS.md 2>/dev/null; then
    exec "$@"
fi
id=$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')
if [ "${#id}" -ne 32 ]; then
    echo 'engine: cannot generate capture ID' >&2
    exec "$@"
fi

# In an engine session the host can see that the gate runs, from a file in the
# worktree's git directory (docs/test-stages.md in engine). It is written off
# to the side: nothing here waits for it, and no failure of it shows.
begin() {
    umask 077
    dir=$(git rev-parse --absolute-git-dir)/engine-gates || return 1
    [ -d "$dir" ] || mkdir "$dir" # not -p: a released worktree stays gone
    cd "$dir" || return 1
    find . -type f -mmin +60 -exec rm -f {} + # left by gates that were killed
    [ ! -e "$id.json" ] || return 0
    printf '{"format":1,"run":"%s","id":"%s","source":"capture","stage":"%s","started":"%s","state":"running"}\n' \
        "${ENGINE_RUN_DIR##*/}" "$id" "$stage" "$started" >"$id.new"
    ln "$id.new" "$id.json" # never over what the gate's own runner wrote first
    rm -f "$id.new"
}
finish() {
    begin || exit 0
    sed 's/"state":"running"/"state":"'"$1"'","ended":"'"$(date -u +%Y-%m-%dT%H:%M:%SZ)"'"/' "$id.json" >"$id.end" &&
        mv "$id.end" last.json && rm -f "$id.json"
    rm -f "$id.new" # the watcher may have been stopped before its own rm
}
# watch lives as long as this script, so that the kill at the end can only
# reach it, even where there was nothing to write.
watch() {
    nap=
    trap 'kill $nap; exit 0' TERM
    begin
    while :; do
        sleep 10 &
        nap=$!
        wait "$nap" || exit 0
        if ! kill -0 $$; then # this script was killed
            finish stopped
            exit 0
        fi
        touch -c "$id.json"
    done
}
watcher=
if [ -n "${ENGINE_RUN_DIR:-}" ] && [ -z "${ENGINE_GATE_STAGE:-}" ]; then
    started=$(date -u +%Y-%m-%dT%H:%M:%SZ)
    # Redirect a group, not the function: dash would keep the gate's output
    # open for a function, and its reader would wait for this to end.
    { watch; } </dev/null >/dev/null 2>&1 &
    watcher=$!
    export ENGINE_GATE_STAGE="$id"
fi

status=0
ENGINE_GATE_CAPTURE="$id" "$@" || status=$?
if [ -n "$watcher" ]; then
    case $status in
    0) ended=passed ;;
    129 | 130 | 137 | 143) ended=stopped ;;
    *) ended=failed ;;
    esac
    { kill "$watcher"; finish "$ended"; } </dev/null >/dev/null 2>&1 &
fi
engine gate record --capture "$id" || echo 'engine: capture unavailable' >&2
exit "$status"
