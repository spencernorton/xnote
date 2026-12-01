#!/bin/bash
# Smoke test for the confined Snap: headless weston plus `snap run xnote`, driven
# only through XNote's own CLI (no synthetic input, see wayland-smoke.sh).
# Run on a runner with a user session bus and XDG_RUNTIME_DIR=/run/user/<uid>.
# Usage:  tests/snap-smoke.sh
set -u

: "${XDG_RUNTIME_DIR:?XDG_RUNTIME_DIR must be the real /run/user/<uid>}"
unset DISPLAY
# snapd's wayland plug only allows sockets named wayland-<digits>.
export WAYLAND_DISPLAY=wayland-42
# No portal or GPU in the headless runner: skip the Settings portal and use Cairo.
export GTK_A11Y=none GDK_DEBUG=no-portals GSK_RENDERER=cairo

WORK="$(mktemp -d)"
DATA="$HOME/snap/xnote/current/.config/xnote"
ERR="$WORK/xnote.err"
XNOTE_PID=""
WESTON_PID=""
trap '[ -n "$XNOTE_PID" ] && kill -9 "$XNOTE_PID" 2>/dev/null; [ -n "$WESTON_PID" ] && kill -9 "$WESTON_PID" 2>/dev/null; rm -rf "$WORK"' EXIT

fail () {
	echo "FAIL: $*" >&2
	{ echo "  alive: $(kill -0 "${XNOTE_PID:-0}" 2>/dev/null && echo yes || echo no)"
	  find "$HOME/snap/xnote" -maxdepth 4 2>/dev/null | head -40
	  ls -la "$XDG_RUNTIME_DIR" 2>&1 | head -20
	  sudo dmesg 2>/dev/null | grep -i 'apparmor.*DENIED' | tail -15; } >&2
	[ -f "$ERR" ] && sed 's/^/    xnote| /' "$ERR" >&2
	[ -f "$WORK/weston.log" ] && sed 's/^/    weston| /' "$WORK/weston.log" >&2
	exit 1
}
diag () {
	{ echo "--- diag: foreground run"; find "$HOME/snap/xnote/x1" -maxdepth 3 -not -path '*/Downloads*' | head -30
	  G_MESSAGES_DEBUG=all timeout 20 snap run xnote --new 2>&1 | tail -40; echo "rc=${PIPESTATUS[0]}"
	  snap run --shell xnote -c 'env | grep -E "WAYLAND|XDG_RUNTIME|XDG_CONFIG|^HOME|SNAP_USER"; ls -la "$XDG_RUNTIME_DIR"' 2>&1 | head -30; } >&2
}
ok () { echo "  ok: $*"; }
wait_for () { for _ in $(seq 1 80); do [ -e "$1" ] && return 0; sleep 0.25; done; return 1; }

weston --backend=headless --socket="$WAYLAND_DISPLAY" --width=1280 --height=1024 \
	>"$WORK/weston.log" 2>&1 &
WESTON_PID=$!
wait_for "$XDG_RUNTIME_DIR/$WAYLAND_DISPLAY" || fail "weston did not create its socket"
ok "headless weston up on $WAYLAND_DISPLAY"

snap run xnote --version >"$WORK/version.out" 2>&1 || fail "snap run xnote --version failed"
ok "xnote --version: $(cat "$WORK/version.out")"

snap run xnote --new >"$WORK/xnote.out" 2>"$ERR" &
XNOTE_PID=$!
wait_for "$DATA/server" || { diag; fail "confined xnote never created its server socket"; }
sleep 5
kill -0 "$XNOTE_PID" 2>/dev/null || fail "confined xnote exited during startup"
ok "confined xnote running on Wayland"

if grep -qE "CRITICAL|WARNING \*\*|assertion .* failed" "$ERR"; then
	fail "confined xnote logged a GTK CRITICAL/WARNING at startup"
fi
ok "no GTK CRITICAL/WARNING at startup"

printf 'SNAP SMOKE PAD\nsecond line\n' >"$HOME/snap/xnote/current/note.txt"
snap run xnote --new-from-file "$HOME/snap/xnote/current/note.txt" || fail "--new-from-file failed"
for _ in $(seq 1 60); do
	grep -qs "SNAP SMOKE PAD" "$DATA"/content-* && break
	sleep 0.25
done
grep -qs "SNAP SMOKE PAD" "$DATA"/content-* || fail "note was not persisted inside the snap data dir"
ok "note persisted under the snap's private config dir"

snap run xnote --quit || fail "--quit failed"
for _ in $(seq 1 60); do kill -0 "$XNOTE_PID" 2>/dev/null || break; sleep 0.25; done
kill -0 "$XNOTE_PID" 2>/dev/null && fail "xnote did not exit after --quit"
ok "clean exit after --quit"
XNOTE_PID=""

if grep -qE "CRITICAL|WARNING \*\*|assertion .* failed" "$ERR"; then
	fail "confined xnote logged a GTK CRITICAL/WARNING during the run"
fi

snap run --shell xnote.cloud-backup -c 'command -v rclone rsync secret-tool' >/dev/null \
	|| fail "bundled rclone/rsync/secret-tool missing from the snap"
ok "rclone, rsync and secret-tool are bundled"

echo "snap-smoke: PASS"
