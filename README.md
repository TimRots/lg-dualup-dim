# lg-dualup-dim

Make the **LG DualUp (28MQ780)** go darker than its own on-screen-menu minimum,
from a GNOME top-bar menu or the command line. The command is called `lgdim`.

At brightness 0 the DualUp still puts out roughly 56–67 nits, which is a lot in a dark
room. `lgdim` talks DDC/CI to the monitor over its USB-C control channel and keeps
dimming below that floor by lowering the monitor's own RGB gains. An optional software
dim through GNOME's gamma table goes darker still.

<table align="center">
  <tr>
    <td><img src="assets/dark-80-backlight.png" width="240" alt="GNOME top bar with a sun icon and the open menu at level 80: amber numeral, slider above the OSD-minimum notch"></td>
    <td><img src="assets/dark-20-night-soft.png" width="240" alt="GNOME top bar with a moon icon and the open menu at level 20: indigo numeral, slider below the OSD-minimum notch, Night mode selected, extra software dim on"></td>
    <td><img src="assets/light-65-reading.png" width="240" alt="Light theme: the open menu at level 65 with the Reading mode selected"></td>
  </tr>
  <tr>
    <td align="center"><b>Before:</b> level 80<br>normal backlight range</td>
    <td align="center"><b>After:</b> level 20<br>below the OSD minimum</td>
    <td align="center">Light theme<br>Reading mode</td>
  </tr>
</table>

The same from a terminal, on a real 28MQ780 (serial redacted):

```console
$ lgdim level
34  backlight   0/100 + gain  70% (below OSD minimum)

$ lgdim info
monitor    DP-1 "LG SDQHD" serial XXXXXXXXXXXX product 0x5BF6
transport  hid:/dev/hidraw3
mccs       0xDF 2.01 (raw 0x0201)
firmware   0xC9 3.03 (raw 0x0303)
brightness 0x10 0 / 100
contrast   0x12 32 / 100
preset     0x14 11 / 65535
mode       0x15 11 / 255
red        0x16 35 / 100
green      0x18 35 / 100
blue       0x1A 35 / 100
```

<sub>Menu images are `make render` output. Screenshots can't show the dimming itself: it happens inside the monitor.</sub>

## TL;DR

```sh
git clone https://github.com/TimRots/lg-dualup-dim && cd lg-dualup-dim
make install      # CLI -> ~/.local/bin/lgdim, menu -> ~/.local/share/gnome-shell/extensions/
sudo make udev    # needed on most systems: lets your user open the monitor's USB control device
```

Log out and back in (GNOME on Wayland only picks up new extensions at login). Then
click the sun icon in the top bar and drag the slider past the **OSD minimum** notch.
`lgdim reset` puts everything back.

No Go toolchain? Use the [prebuilt files](#prebuilt-files-no-go-needed) instead.

## What it does

One slider, one scale from 0 to 100:

| Level | What changes | Colour in the menu |
|---|---|---|
| 100 → 50 | the real backlight, 100 → 0 (the normal OSD range) | amber, sun icon |
| 50 | the OSD minimum: backlight 0, gains untouched | notch on the slider |
| 50 → 0 | backlight stays 0, R/G/B gain drops from 100 % to 4 % | indigo, moon icon |

- **Modes:** named levels (Reading 65, Normal 50, Evening 35, Night 20, Dark room 8).
  Replace them with your own in `~/.config/lgdim/modes.json`:
  `[{"name": "Night", "level": 20}, …]`.
- **Extra software dim:** halves the light again through Mutter's gamma table. It is
  one-shot: a Night Light change, a hotplug or a resume undoes it, and the menu shows
  when that has happened.
- **Scroll** on the panel icon to change the level by 5 without opening the menu.
- **Reset to saved baseline:** before its first write, `lgdim` saves the monitor's
  current settings to `~/.config/lgdim/baseline-<serial>.json`. Reset restores them.

Gain changes are stored **in the monitor**. They survive reboots, power cycles and
other computers, and no compositor can undo them.

## Requirements

- An LG DualUp (28MQ780) connected by USB-C. The control channel is the monitor's USB
  HID device, `043e:9a39` "LG Monitor Controls". Untested but expected to work:
  DisplayPort/HDMI plus the USB upstream cable, or `-transport i2c` (DDC over the
  display cable, needs root) when there is no USB link.
- Linux. Building from source needs Go 1.26; the prebuilt files don't.
- GNOME Shell 51 for the menu. The CLI's monitor commands don't need GNOME; `soft` and
  `gamma` need Mutter.
- Access to the HID device. Most distributions only give root access to `/dev/hidraw*`,
  so run `sudo make udev` once. It installs [`contrib/70-lgdim.rules`](contrib/70-lgdim.rules), which
  grants the logged-in user access to this one device and nothing else.

Tested on Fedora 45, kernel 7.3, GNOME Shell / Mutter 51.1 (Wayland) and an Intel iGPU.
Other LG monitors that expose the same HID bridge may work, but none has been tested.

## Install

### From source

```sh
make install      # build, install the CLI and the extension for this user
make uninstall    # remove both
sudo make udev    # udev rule for the HID device (see Requirements)
```

CLI only:

```sh
go install github.com/TimRots/lg-dualup-dim/cmd/lgdim@latest
```

### Prebuilt files (no Go needed)

```sh
v=v0.1.1 arch=amd64    # or arch=arm64 (cross-compiled, not tested on hardware)
url=https://github.com/TimRots/lg-dualup-dim/releases/download/$v
curl -fL --remote-name-all "$url/lgdim_${v}_linux_$arch.tar.gz" \
  "$url/lgdim_${v}_gnome-extension.zip" "$url/SHA256SUMS"
sha256sum -c --ignore-missing SHA256SUMS
tar xzf "lgdim_${v}_linux_$arch.tar.gz"

# the command
install -Dm755 "lgdim_${v}_linux_$arch/lgdim" ~/.local/bin/lgdim
# access to the monitor's USB control device
sudo install -Dm644 "lgdim_${v}_linux_$arch/70-lgdim.rules" /etc/udev/rules.d/70-lgdim.rules
sudo udevadm control --reload && sudo udevadm trigger --subsystem-match=hidraw
# the menu (GNOME Shell 51)
gnome-extensions install --force "lgdim_${v}_gnome-extension.zip"
```

Log out and back in, then run `gnome-extensions enable lgdim@lgdim.local`.

### Notes

The extension looks for `lgdim` in `PATH`, then in `~/.local/bin`. If the menu doesn't
show after logging back in, run `gnome-extensions enable lgdim@lgdim.local`.
The icon is hidden while no LG monitor is connected.

## Command line

```sh
lgdim info                      # model, firmware, brightness, contrast, preset, gains
lgdim level                     # current level, e.g. "50  backlight   0/100"
lgdim level 20                  # below the OSD minimum
lgdim mode Night                # apply a named mode
lgdim adjust                    # interactive: Up/Down (k/j), Enter keeps, q/Esc undoes
lgdim dim 30                    # backlight 0, gain at 30 % of normal
lgdim soft 50                   # extra software dim (GNOME gamma, one-shot); soft 100 = off
lgdim -revert-after 20s dim 10  # try a level; it undoes itself unless you press Enter
lgdim reset                     # restore the saved baseline, clear the software dim
lgdim status                    # what the GPU applies right now (CTM and gamma LUT)
lgdim version                   # include this in bug reports
```

`lgdim -h` lists everything, including raw `get` / `set` for VCP codes. `set` only
accepts a small allow-list: brightness, contrast, colour preset, picture mode, R/G/B
gain and sharpness. Everything else is refused.

## Caveats

- **Below the floor is digital.** Gain, like the gamma table, lowers white but not
  black. Contrast drops and dark gradients get fewer steps. Only a lower backlight
  would fix that, and the firmware doesn't allow one (see below).
- **Uncalibrated.** "Gain 30 %" is not "30 % of the light". Panel gamma makes light fall
  faster, roughly `gain^2.2`.
- **Colour preset.** Writing any gain switches the monitor to its *User* colour
  preset, so the tint can shift slightly. `reset` restores the original preset.
- Gain never goes below 4 %. 0 could blank the panel.
- Not affiliated with LG. This writes monitor settings over DDC/CI: use at your own
  risk. `lgdim reset` and the OSD's own factory reset are the ways back.

## How it got there

For anyone who wants the details, or wants to do the same for another monitor.

### The floor is real

At OSD brightness 0, the monitor already reads VCP `0x10 = 0` over DDC/CI. Reviews
measured about 56 nits (Tom's Hardware) and 63–67 cd/m² (Prad.de) at that setting.
That left four options, from most to least real:

1. Lower the backlight below its floor: hidden setting, service menu or other firmware.
2. Dim in the monitor's scaler: contrast or RGB gain, stored in the monitor.
3. Dim on the GPU: scale the gamma table through the compositor.
4. A firmware update that moves the floor.

Options 2 and 3 stack. That's what `lgdim` does.

### Finding the control channel

`lsusb` shows `043e:9a39` behind the monitor's internal USB hub. (`usb.ids` calls it
"27UP850": LG reuses the product ID across many models.) The HID device names itself
`LG Monitor Controls`, and its `HID_UNIQ` is the same serial as the monitor's EDID.
`lgdim` uses that to pair the DRM connector with the right HID device at runtime.

Its report descriptor is a single vendor collection (usage page `0xFF00`) with 64-byte
input, output and feature reports and **no report IDs**. It is not the standard USB
Monitor Control Class. It is the NXP LPC11U68 bridge that LG's own OnScreen Control and
firmware updater use.

### DDC/CI inside HID reports

[shinyquagsire23's "LG DDC/CI control via python hidapi"](https://gist.github.com/shinyquagsire23/f6b2adef253c6c3ab557a4852bf3abad)
showed that the bridge wraps an ordinary DDC/CI (VESA MCCS) frame in an 8-byte LG
header:

```
write:  08 01 55 03 <len> 00 03 37 | <DDC/CI frame>      padded to 64 bytes
read:   08 02 55 04 0b    00 0b 37 | <same frame>        0x0b = reply bytes expected
reply:  0f 02 55 00 | 6E 88 02 <result> <vcp> <type> <max> <cur> <chk>
```

The DDC/CI reply inside is **byte-for-byte identical** to the same request over I2C
(`/dev/i2c-N`, address `0x37`). That was checked on non-zero values, so an empty buffer
couldn't pass as a match. A Set VCP needs only the first report. On Linux, hidraw
expects a leading `00` before an unnumbered report, so each write is 65 bytes. HID is the
default transport because it works without root; I2C is the fallback.

### Firmware: nothing to update

LG's updater reads a fixed file per model
(`lmu.lge.com/.../fw/28MQ780/FWLatestVersion.txt`). As of November 2026 it still points
to the only package ever published, `SV3.03 / PV0.12.16 / NV4.18`, dated 2022-12-19. The
scaler version `SV3.03` matches VCP `0xC9 = 0x0303`, so it is already installed. A
patched scaler image (MStar MST9W00V4, see shinyquagsire23's
[firmware notes](https://gist.github.com/shinyquagsire23/7ddd17d1569acb21920683866570cb35))
could in theory lower the PWM floor. Flashing it
goes through a reverse-engineered ISP path that has bricked at least one unit, and you
can't come back from it without an SPI programmer. Not attempted.

### Dimming in the monitor: RGB gain

The video gains (`0x16 / 0x18 / 0x1A`, 0–100, default 50) are applied in the scaler and
stored in the monitor. They are still there after a power cycle. Several surprises:

- **Writing any gain flips the colour preset** (`0x14`) from 3 to 11 (User). So restores
  write the gains first and the preset last. Otherwise the gain write flips the preset
  back.
- **After a preset change the monitor is busy** and answers with garbage, so reads back
  off at 40 / 100 / 200 / 400 / 800 ms, with 500 ms of settle time after a preset write.
- **Writes get silently dropped.** In a stress loop, 2 of 12 `dim` calls didn't take,
  and once that left R, G and B unequal (a visible tint). A probe that read back every
  ~150 ms showed that a Set VCP sometimes just vanishes. For ~300 ms after a gain
  write, reads return stale capability-string bytes or shifted frames. Every reply is
  now checked: source byte, length, checksum, opcode, echoed code and result. Writes are
  verified: write, wait, read back, re-send only what didn't take, up to 4 rounds. After
  that fix: 0 failures in 12.
- R, G and B are written back to back and read back together, so the picture never
  shows one channel changed and the others not.

### Dimming on the GPU: Mutter's gamma table

Mutter's `org.gnome.Mutter.DisplayConfig` D-Bus API has `SetCrtcGamma` and
`SetOutputCTM`. A read-only KMS reader (`lgdim status`, which opens the DRM device
without master and enables `DRM_CLIENT_CAP_ATOMIC`) showed what actually reaches the
hardware:

- `SetOutputCTM` is accepted without error but **does nothing** on Mutter 51.
- `SetCrtcGamma` **works**. Scaling Mutter's current table, instead of writing a fresh
  one, keeps Night Light's tint.
- **Mutter overwrites the table** on every Night Light change, and is expected to on
  hotplug and resume too.

A watcher that re-applied the dim whenever Mutter overwrote it made things worse.
Night Light *fades*, writing a new table at every step, so the screen flashed bright and
dim over and over. Faster polling only makes shorter flashes, and debouncing makes one
long one. So software dim is one-shot, and the default path lives in the monitor.

Light goes roughly as signal^2.2. To get a fraction `f` of the light, `soft` scales the
table by `s = f^(1/2.2)` (50 % → 0.730). It remembers both Mutter's table and its own,
so running it twice doesn't compound.

### One scale for a slider

Two mechanisms became one number:

- level ≥ 50: backlight = `(level − 50) × 2`
- level < 50: gain % = `4 + level / 50 × 96`

Ordering keeps the picture sane. The backlight reaches 0 before the gains drop, and the
gains are back to baseline before the backlight rises. A `flock` on
`$XDG_RUNTIME_DIR/lgdim-<uid>.lock` stops the menu and a terminal from interleaving
reports on the HID bridge.

### Leads not pursued

These would lower the *real* backlight, and with it the black level, but each can brick
the monitor:

- LG private VCP codes (`0xE3`, `0xE4` subcommands, …) guessed by third parties.
- The service menu, reported for other LG joystick models but not confirmed on the
  DualUp. Someone bricked a 34GL750 from it.
- A patched scaler firmware (above).

If you try any of these, please open an issue with what you found.

## Development

```sh
make test         # Go unit tests (replies, EDID and capability string captured from a real 28MQ780)
make render       # menu screenshots from a sandboxed headless GNOME Shell with a fake lgdim
make dist         # release files in dist/, from a clean and tagged checkout
make stylesheets  # regenerate the extension CSS from gnome-extension/tools/gen-stylesheets.py
```

`make render` never touches the monitor or your session. It runs its own D-Bus session,
in-memory GSettings and temporary XDG directories, and writes PNGs to
`/tmp/lgdim-harness/out`.

```
cmd/lgdim/          CLI
internal/ddc/       DDC/CI framing, Get/Set VCP, capabilities, HID and I2C transports
internal/monitor/   runtime discovery: DRM connector + EDID <-> hidraw by serial
internal/mutter/    Mutter DisplayConfig client (gamma)
internal/drm/       read-only KMS reader (CTM, gamma LUT)
gnome-extension/    GNOME Shell 51 top-bar menu (runs the CLI for every action)
test/shell-harness/ headless render harness
contrib/            udev rule
scripts/            release build
```

## License

[MIT](LICENSE)
