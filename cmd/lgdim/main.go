// Command lgdim controls an LG monitor over DDC/CI (USB HID or I2C) and can
// dim it below the OSD minimum. See README.md.
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/TimRots/lg-dualup-dim/internal/ddc"
	"github.com/TimRots/lg-dualup-dim/internal/monitor"
)

var (
	flagMonitor   = flag.String("monitor", "", "LG monitor to use: EDID serial or DRM connector (default: the only one)")
	flagTransport = flag.String("transport", "auto", "DDC/CI transport: auto, hid or i2c")
	flagRevert    = flag.Duration("revert-after", 0, "for write commands: restore the previous state after this long unless Enter is pressed")
)

const usage = `lgdim - dim an LG monitor below its OSD minimum

usage: lgdim [flags] <command> [args]

Monitor (DDC/CI):
  list                       list LG monitors and their control channels
  info                       model, firmware and the dimming-related settings
  caps                       print the MCCS capability string
  dump                       read every VCP code the monitor advertises
  get <code>                 read one VCP code
  set <code> <value>         write an allow-listed VCP code
Software (GNOME/Mutter):
  gamma                      show the gamma LUT Mutter reports for the monitor's CRTC
  status                     show what KMS applies right now (CTM and gamma LUT, read-only)
Dimming:
  dim <percent>              backlight to its floor, then lower the monitor's R/G/B gain to
                             <percent> of normal (4..100; 100 = OSD minimum). Stored in the
                             monitor; uncalibrated: light falls faster than the number
  adjust                     interactive slider over backlight and gain (needs a terminal)
  soft <percent>             extra software dim via GNOME's gamma LUT (1..100, 100 = off).
                             One-shot: Night Light changes, hotplug and resume undo it
  level [0..100]             one scale for everything: 100..50 = backlight 100..0,
                             50..0 = below the OSD minimum (gain 100%..4%). No arg: show
  modes [--json]             list the named presets (~/.config/lgdim/modes.json)
  mode <name>                apply a named preset, e.g. "lgdim mode Night"
  state [--json]             level, mode and software-dim state (used by the GNOME extension)
  reset                      restore the saved monitor baseline and clear the software dim
  gain <1..100>              raw R/G/B gain, for experiments
Other:
  version                    print the lgdim version

Codes: hex (0x12) or a name: brightness contrast red green blue sharpness preset mode

Exit status: 0 ok, 1 error, 2 no command given, 3 no LG monitor connected

Flags:
`

var codeNames = map[string]byte{
	"brightness": 0x10, "contrast": 0x12, "preset": 0x14, "mode": 0x15,
	"red": 0x16, "green": 0x18, "blue": 0x1A, "sharpness": 0x87,
}

func codeName(c byte) string {
	for n, v := range codeNames {
		if v == c {
			return n
		}
	}
	return ""
}

// writable lists the only codes lgdim will write. Everything else (factory
// resets 0x04/05/08, input 0x60, power 0xD6, LG vendor codes 0xEF/F4-FF,
// black levels 0x6C/6E/70) is refused.
var writable = map[byte]bool{0x10: true, 0x12: true, 0x14: true, 0x15: true, 0x16: true, 0x18: true, 0x1A: true, 0x87: true}

func parseCode(s string) (byte, error) {
	if c, ok := codeNames[strings.ToLower(s)]; ok {
		return c, nil
	}
	v, err := strconv.ParseUint(s, 0, 8)
	if err != nil {
		return 0, fmt.Errorf("bad VCP code %q (use hex like 0x12 or a name)", s)
	}
	return byte(v), nil
}

// exitNoMonitor lets callers tell "nothing connected" from a real failure. The
// GNOME extension hides its icon on it (EXIT_NO_MONITOR in extension.js).
const exitNoMonitor = 3

func main() {
	flag.Usage = func() {
		fmt.Fprint(os.Stderr, usage)
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() == 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(flag.Arg(0), flag.Args()[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "lgdim:", err)
		if errors.Is(err, monitor.ErrNoMonitor) {
			os.Exit(exitNoMonitor)
		}
		os.Exit(1)
	}
}

func run(cmd string, args []string) error {
	switch cmd {
	case "list", "gamma", "status", "modes", "version":
		// No DDC/CI traffic; no lock needed.
	default:
		unlock, err := lockMonitor()
		if err != nil {
			return err
		}
		defer unlock()
	}
	switch cmd {
	case "list":
		return cmdList()
	case "info":
		return withDisplay(func(m monitor.Monitor, d *ddc.Display) error { return cmdInfo(m, d) })
	case "caps":
		return withDisplay(func(_ monitor.Monitor, d *ddc.Display) error {
			s, err := d.Capabilities()
			if err == nil {
				fmt.Println(s)
			}
			return err
		})
	case "dump":
		return withDisplay(func(_ monitor.Monitor, d *ddc.Display) error { return cmdDump(d) })
	case "get":
		if len(args) != 1 {
			return errors.New("usage: get <code>")
		}
		code, err := parseCode(args[0])
		if err != nil {
			return err
		}
		return withDisplay(func(_ monitor.Monitor, d *ddc.Display) error {
			v, err := d.GetVCP(code)
			if err != nil {
				return err
			}
			fmt.Printf("0x%02X %s cur=%d max=%d\n", code, codeName(code), v.Cur, v.Max)
			return nil
		})
	case "set":
		if len(args) != 2 {
			return errors.New("usage: set <code> <value>")
		}
		code, err := parseCode(args[0])
		if err != nil {
			return err
		}
		val, err := strconv.ParseUint(args[1], 0, 16)
		if err != nil {
			return fmt.Errorf("bad value %q", args[1])
		}
		return withDisplay(func(m monitor.Monitor, d *ddc.Display) error {
			return cmdSet(m, d, code, uint16(val))
		})
	case "gamma":
		return cmdGamma(args)
	case "gain":
		return cmdGain(args)
	case "status":
		return cmdStatus()
	case "dim":
		return cmdDim(args)
	case "reset":
		return cmdReset()
	case "adjust":
		return cmdAdjust()
	case "soft":
		return cmdSoft(args)
	case "level":
		return cmdLevel(args)
	case "modes":
		return cmdModes(args)
	case "mode":
		return cmdMode(args)
	case "state":
		return cmdState(args)
	case "version":
		fmt.Println("lgdim", versionString())
		return nil
	default:
		flag.Usage()
		return fmt.Errorf("unknown command %q", cmd)
	}
}

func findMonitor() (monitor.Monitor, error) {
	ms, err := monitor.Find()
	if err != nil {
		return monitor.Monitor{}, err
	}
	return monitor.Select(ms, *flagMonitor)
}

func openTransport(m monitor.Monitor) (ddc.Transport, error) {
	var errs []error
	if *flagTransport == "auto" || *flagTransport == "hid" {
		if m.HIDRaw != "" {
			t, err := ddc.OpenHID(m.HIDRaw)
			if err == nil {
				return t, nil
			}
			errs = append(errs, err)
		} else {
			errs = append(errs, errors.New("no LG HID control device with this serial (is the USB upstream cable connected?)"))
		}
	}
	if *flagTransport == "auto" || *flagTransport == "i2c" {
		if m.I2C != "" {
			t, err := ddc.OpenI2C(m.I2C)
			if err == nil {
				return t, nil
			}
			errs = append(errs, fmt.Errorf("%w (i2c needs root or a udev rule)", err))
		} else {
			errs = append(errs, errors.New("connector has no ddc i2c bus"))
		}
	}
	if len(errs) == 0 {
		return nil, fmt.Errorf("unknown transport %q", *flagTransport)
	}
	return nil, errors.Join(errs...)
}

func withDisplay(fn func(monitor.Monitor, *ddc.Display) error) error {
	m, err := findMonitor()
	if err != nil {
		return err
	}
	t, err := openTransport(m)
	if err != nil {
		return err
	}
	defer t.Close()
	return fn(m, &ddc.Display{T: t})
}

func cmdList() error {
	ms, err := monitor.Find()
	if err != nil {
		return err
	}
	if len(ms) == 0 {
		fmt.Println("no LG monitors connected")
	}
	for _, m := range ms {
		fmt.Printf("%s  %q  serial=%s  product=0x%04X  i2c=%s  hid=%s\n",
			m.Connector, m.Name, m.Serial, m.Product, orNone(m.I2C), orNone(m.HIDRaw))
	}
	return nil
}

func orNone(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func cmdInfo(m monitor.Monitor, d *ddc.Display) error {
	fmt.Printf("monitor    %s %q serial %s product 0x%04X\n", m.Connector, m.Name, m.Serial, m.Product)
	fmt.Printf("transport  %s\n", d.T.Name())
	for _, c := range []byte{0xDF, 0xC9, 0x10, 0x12, 0x14, 0x15, 0x16, 0x18, 0x1A} {
		v, err := d.GetVCP(c)
		label := codeName(c)
		switch c {
		case 0xDF:
			label = "mccs"
		case 0xC9:
			label = "firmware"
		}
		switch {
		case err != nil:
			fmt.Printf("%-10s 0x%02X error: %v\n", label, c, err)
		case c == 0xDF || c == 0xC9:
			fmt.Printf("%-10s 0x%02X %d.%02d (raw 0x%04X)\n", label, c, v.Cur>>8, v.Cur&0xFF, v.Cur)
		default:
			fmt.Printf("%-10s 0x%02X %d / %d\n", label, c, v.Cur, v.Max)
		}
	}
	return nil
}

func cmdDump(d *ddc.Display) error {
	s, err := d.Capabilities()
	if err != nil {
		return err
	}
	caps, err := ddc.ParseVCPCaps(s)
	if err != nil {
		return err
	}
	for c := 0; c < 256; c++ {
		if _, ok := caps[byte(c)]; !ok {
			continue
		}
		v, err := d.GetVCP(byte(c))
		if err != nil {
			fmt.Printf("0x%02X %-10s %v\n", c, codeName(byte(c)), err)
			continue
		}
		fmt.Printf("0x%02X %-10s cur=%-6d max=%-6d type=%d\n", c, codeName(byte(c)), v.Cur, v.Max, v.Type)
	}
	return nil
}

// checkWritable enforces the allow-list, the advertised value list and the
// reported maximum.
func checkWritable(d *ddc.Display, code byte, val uint16) (ddc.VCPValue, error) {
	if !writable[code] {
		return ddc.VCPValue{}, fmt.Errorf("refusing to write VCP 0x%02X: not on lgdim's allow-list", code)
	}
	cur, err := d.GetVCP(code)
	if err != nil {
		return ddc.VCPValue{}, err
	}
	if val > cur.Max {
		return ddc.VCPValue{}, fmt.Errorf("value %d is above the monitor's max %d for 0x%02X", val, cur.Max, code)
	}
	if code == 0x14 || code == 0x15 {
		s, err := d.Capabilities()
		if err != nil {
			return ddc.VCPValue{}, err
		}
		caps, err := ddc.ParseVCPCaps(s)
		if err != nil {
			return ddc.VCPValue{}, err
		}
		ok := false
		for _, a := range caps[code] {
			ok = ok || a == val
		}
		if !ok {
			return ddc.VCPValue{}, fmt.Errorf("value 0x%02X is not advertised for 0x%02X (allowed: % X)", val, code, caps[code])
		}
	}
	return cur, nil
}

func cmdSet(m monitor.Monitor, d *ddc.Display, code byte, val uint16) error {
	cur, err := checkWritable(d, code, val)
	if err != nil {
		return err
	}
	if err := ensureBaseline(m, d); err != nil {
		return err
	}
	if err := d.SetVCPVerified(code, val); err != nil {
		return err
	}
	fmt.Printf("0x%02X %s %d -> %d\n", code, codeName(code), cur.Cur, val)
	return maybeRevert(func() error {
		fmt.Printf("restoring 0x%02X to %d\n", code, cur.Cur)
		return d.SetVCPVerified(code, cur.Cur)
	})
}

// maybeRevert implements -revert-after: wait, then undo, unless the user
// presses Enter first (only possible when stdin is a terminal).
func maybeRevert(undo func() error) error {
	if *flagRevert <= 0 {
		return nil
	}
	keep := make(chan struct{})
	if _, err := unix.IoctlGetTermios(int(os.Stdin.Fd()), unix.TCGETS); err == nil {
		fmt.Printf("press Enter within %s to keep this change\n", *flagRevert)
		go func() {
			if _, err := bufio.NewReader(os.Stdin).ReadString('\n'); err == nil {
				close(keep)
			}
		}()
	} else {
		fmt.Printf("reverting in %s\n", *flagRevert)
	}
	// Ctrl-C or SIGTERM during the wait undoes the change right away rather
	// than leaving it applied.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigs)
	select {
	case <-keep:
		fmt.Println("kept")
		return nil
	case <-sigs:
		fmt.Println()
		return undo()
	case <-time.After(*flagRevert):
		return undo()
	}
}
