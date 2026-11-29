#!/usr/bin/env python3
"""Add (or with --remove, drop) an extension UUID in org.gnome.shell
enabled-extensions. On Wayland a newly installed extension is only discovered at
login, so `gnome-extensions enable` cannot see it yet; this setting makes GNOME
Shell load it at the next login."""
import ast
import subprocess
import sys


def main() -> None:
    remove = "--remove" in sys.argv[1:]
    uuid = [a for a in sys.argv[1:] if a != "--remove"][0]
    out = subprocess.run(["gsettings", "get", "org.gnome.shell", "enabled-extensions"],
                         check=True, capture_output=True, text=True).stdout.strip()
    if out.startswith("@as "):
        out = out[len("@as "):]
    cur = list(ast.literal_eval(out))
    new = [u for u in cur if u != uuid] if remove else cur + ([] if uuid in cur else [uuid])
    if new != cur:
        subprocess.run(["gsettings", "set", "org.gnome.shell", "enabled-extensions", str(new)], check=True)


if __name__ == "__main__":
    main()
