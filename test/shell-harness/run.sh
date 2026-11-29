#!/usr/bin/env bash
# Render the LG Monitor Dimmer menu in a sandboxed headless GNOME Shell and
# write screenshots. Uses a fake lgdim (never touches the monitor), its own
# D-Bus session, in-memory GSettings and temporary XDG dirs, so the real
# session and settings are not affected.
#
# usage: test/shell-harness/run.sh [OUTDIR] [scenario,scenario...]
#
# LGDIM_REAL=1 uses the installed ~/.local/bin/lgdim (real monitor, real config,
# real session bus) instead of the fake. Only pick scenarios that open the menu
# (for example dark-50-normal): the others click, scroll or write.
set -euo pipefail

repo="$(cd "$(dirname "$0")/../.." && pwd)"
out="${1:-/tmp/lgdim-harness/out}"
only="${2:-}"
root="$(mktemp -d /tmp/lgdim-harness.XXXXXX)"
pid=""
# Kill the whole process group: killing dbus-run-session alone leaves gnome-shell running.
cleanup() {
  if [[ -n "$pid" ]]; then
    kill -TERM -- "-$pid" 2>/dev/null || true
    sleep 1
    kill -KILL -- "-$pid" 2>/dev/null || true
  fi
  rm -rf "$root"
}
trap cleanup EXIT

mkdir -p "$out" "$root/data/gnome-shell/extensions" "$root/sys/gnome-shell/modes" \
  "$root/config" "$root/cache" "$root/state" "$root/bin"
rm -f "$out"/*.png "$out/done" "$out/error.txt"
cp -r "$repo/gnome-extension/lgdim@lgdim.local" "$root/data/gnome-shell/extensions/"
cp -r "$repo/test/shell-harness/lgdim-harness@lgdim.local" "$root/data/gnome-shell/extensions/"
cp "$repo/test/shell-harness/modes/lgtest.json" "$root/sys/gnome-shell/modes/"
if [[ "${LGDIM_REAL:-}" == 1 ]]; then
  [[ -n "$only" ]] || { echo "LGDIM_REAL=1 needs an explicit read-only scenario list" >&2; exit 2; }
  cat > "$root/bin/lgdim" <<WRAP
#!/bin/sh
echo "\$*" >> "$out/lgdim-calls.log"
XDG_CONFIG_HOME="$HOME/.config" DBUS_SESSION_BUS_ADDRESS="${DBUS_SESSION_BUS_ADDRESS:-}" exec "$HOME/.local/bin/lgdim" "\$@"
WRAP
  chmod +x "$root/bin/lgdim"
else
  cp "$repo/test/shell-harness/bin/lgdim" "$root/bin/lgdim"
fi
echo '{}' > "$root/state.json"

export XDG_DATA_HOME="$root/data"
export XDG_DATA_DIRS="$root/sys:/usr/local/share:/usr/share"
export XDG_CONFIG_HOME="$root/config" XDG_CACHE_HOME="$root/cache" XDG_STATE_HOME="$root/state"
export GSETTINGS_BACKEND=memory
export PATH="$root/bin:/usr/bin:/bin"
export LGDIM_FAKE_STATE="$root/state.json" LGDIM_FAKE_LOG="$out/lgdim-calls.log"
export LGDIM_HARNESS_OUT="$out" LGDIM_HARNESS_ONLY="$only"
: > "$out/lgdim-calls.log"

# setsid: own process group (pgid = $pid), so cleanup can stop every child.
setsid dbus-run-session -- gnome-shell --headless --virtual-monitor 1280x800 --no-x11 \
  --wayland-display "lgdim-harness-$$" --mode=lgtest >"$out/shell.log" 2>&1 &
pid=$!
for _ in $(seq 1 120); do
  [[ -e "$out/done" || -e "$out/error.txt" ]] && break
  kill -0 "$pid" 2>/dev/null || break
  sleep 1
done
kill -TERM -- "-$pid" 2>/dev/null || true
wait "$pid" 2>/dev/null || true

if [[ -e "$out/error.txt" ]]; then
  echo "harness error:"; cat "$out/error.txt"; exit 1
fi
if [[ ! -e "$out/done" ]]; then
  echo "harness did not finish; last shell log lines:"; tail -40 "$out/shell.log"; exit 1
fi
grep -iE 'lgdim|JS ERROR|harness' "$out/shell.log" | grep -v 'harness: wrote' || true
ls "$out"/*.png
