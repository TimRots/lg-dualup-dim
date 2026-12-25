package main

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/TimRots/lg-dualup-dim/internal/ddc"
	"github.com/TimRots/lg-dualup-dim/internal/monitor"
)

// Monitor-side dimming. The backlight (0x10) bottoms out at the OSD minimum;
// below that, lgdim lowers the scaler's red/green/blue gain (0x16/18/1A).
// That is digital: white gets darker, black does not. The monitor keeps the
// values itself, so nothing on the PC has to stay running.

var gainCodes = [3]byte{0x16, 0x18, 0x1A}

// minGainPercent keeps the picture from going fully black. Gain 2 of the
// default 50 was tried on the 28MQ780 without trouble.
const minGainPercent = 4

// baselineGains returns the R/G/B gains to treat as 100%. They come from the
// baseline snapshot, so repeated dims do not compound.
func baselineGains(m monitor.Monitor, d *ddc.Display) ([3]uint16, error) {
	if err := ensureBaseline(m, d); err != nil {
		return [3]uint16{}, err
	}
	b, err := loadBaseline(m.Serial)
	if err != nil {
		return [3]uint16{}, err
	}
	var g [3]uint16
	for i, c := range gainCodes {
		v, ok := b.Values[fmt.Sprintf("0x%02X", c)]
		if !ok {
			return g, fmt.Errorf("baseline has no value for 0x%02X", c)
		}
		g[i] = v
	}
	return g, nil
}

func scaleGains(base [3]uint16, pct float64) [3]uint16 {
	var g [3]uint16
	for i, v := range base {
		g[i] = uint16(max(1, math.Round(float64(v)*pct/100)))
	}
	return g
}

// setGains writes R, G and B back-to-back (so there is no visible tint step
// between them), then verifies and re-sends any that were dropped. Writing
// any gain makes the 28MQ780 switch its color preset (0x14) to User (0x0B).
func setGains(d *ddc.Display, v [3]uint16) error {
	ws := make([]ddc.Write, 3)
	for i, code := range gainCodes {
		ws[i] = ddc.Write{Code: code, Value: v[i]}
	}
	return d.SetVCPsVerified(150*time.Millisecond, ws...)
}

func readGains(d *ddc.Display) ([3]uint16, error) {
	var g [3]uint16
	for i, code := range gainCodes {
		v, err := d.GetVCP(code)
		if err != nil {
			return g, err
		}
		g[i] = v.Cur
	}
	return g, nil
}

// restorePreset puts the color preset back. The value came from the monitor
// itself, so the advertised-value check does not apply (the 28MQ780 reports
// preset 3, which its capability string does not list).
func restorePreset(d *ddc.Display, want uint16) error {
	cur, err := d.GetVCP(0x14)
	if err != nil || cur.Cur == want {
		return err
	}
	fmt.Printf("0x14 preset %d -> %d\n", cur.Cur, want)
	// The monitor is busy for a while after a preset change.
	return d.SetVCPsVerified(500*time.Millisecond, ddc.Write{Code: 0x14, Value: want})
}

func baselineValue(serial string, code byte) (uint16, bool) {
	b, err := loadBaseline(serial)
	if err != nil {
		return 0, false
	}
	v, ok := b.Values[fmt.Sprintf("0x%02X", code)]
	return v, ok
}

// hwLevel is one position on the combined dimming scale.
type hwLevel struct {
	Backlight   uint16  // 0x10, 0..100
	GainPercent float64 // percent of the baseline gains, 100 = untouched
}

func (l hwLevel) String() string {
	if l.GainPercent >= 100 {
		return fmt.Sprintf("backlight %3d/100", l.Backlight)
	}
	s := fmt.Sprintf("backlight %3d/100 + gain %3.0f%%", l.Backlight, l.GainPercent)
	if l.Backlight == 0 {
		s += " (below OSD minimum)"
	}
	return s
}

// offScale reports a state lgdim never sets itself: gain lowered while the
// backlight is on, for example after raising the brightness in the OSD.
func (l hwLevel) offScale() bool { return l.GainPercent < 100 && l.Backlight > 0 }

// applyLevel moves the monitor to l. The backlight goes to 0 before the gain
// is lowered, and the gain goes back to baseline before the backlight rises.
func applyLevel(m monitor.Monitor, d *ddc.Display, l hwLevel) error {
	base, err := baselineGains(m, d)
	if err != nil {
		return err
	}
	cur, err := readGains(d)
	if err != nil {
		return err
	}
	want := base
	if l.GainPercent < 100 {
		want = scaleGains(base, l.GainPercent)
	}
	bl, err := d.GetVCP(0x10)
	if err != nil {
		return err
	}
	if l.GainPercent < 100 && bl.Cur != 0 {
		if err := d.SetVCPVerified(0x10, 0); err != nil {
			return err
		}
		bl.Cur = 0
	}
	if cur != want {
		if err := setGains(d, want); err != nil {
			return err
		}
		if want == base {
			// Back at full gain: return to the preset the user had.
			if p, ok := baselineValue(m.Serial, 0x14); ok {
				if err := restorePreset(d, p); err != nil {
					return err
				}
			}
		}
	}
	if bl.Cur != l.Backlight {
		if err := d.SetVCPVerified(0x10, l.Backlight); err != nil {
			return err
		}
	}
	return nil
}

func currentLevel(m monitor.Monitor, d *ddc.Display) (hwLevel, error) {
	base, err := baselineGains(m, d)
	if err != nil {
		return hwLevel{}, err
	}
	cur, err := readGains(d)
	if err != nil {
		return hwLevel{}, err
	}
	bl, err := d.GetVCP(0x10)
	if err != nil {
		return hwLevel{}, err
	}
	pct := 100.0
	if base[1] > 0 {
		pct = min(100, float64(cur[1])/float64(base[1])*100)
	}
	return hwLevel{Backlight: bl.Cur, GainPercent: pct}, nil
}

func parsePercent(s string, lo float64) (float64, error) {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v < lo || v > 100 {
		return 0, fmt.Errorf("percent must be %g..100, got %q", lo, s)
	}
	return v, nil
}

// cmdDim: backlight to its floor, then R/G/B gain to <percent> of baseline.
func cmdDim(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: dim <percent>   (4..100 of the normal gain; 100 = OSD minimum)")
	}
	pct, err := parsePercent(args[0], minGainPercent)
	if err != nil {
		return err
	}
	return withDisplay(func(m monitor.Monitor, d *ddc.Display) error {
		prev, err := currentLevel(m, d)
		if err != nil {
			return err
		}
		l := hwLevel{Backlight: 0, GainPercent: pct}
		if err := applyLevel(m, d, l); err != nil {
			return err
		}
		fmt.Printf("%s -> %s\n", prev, l)
		return maybeRevert(func() error {
			fmt.Printf("restoring %s\n", prev)
			return applyLevel(m, d, prev)
		})
	})
}

// cmdGain sets all three gains to one raw value, for experiments.
func cmdGain(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: gain <1..100>   (raw value for red, green and blue)")
	}
	v, err := strconv.ParseUint(args[0], 10, 16)
	if err != nil || v < 1 || v > 100 {
		return fmt.Errorf("gain must be 1..100, got %q", args[0])
	}
	return withDisplay(func(m monitor.Monitor, d *ddc.Display) error {
		if err := ensureBaseline(m, d); err != nil {
			return err
		}
		preset, err := d.GetVCP(0x14)
		if err != nil {
			return err
		}
		old, err := readGains(d)
		if err != nil {
			return err
		}
		if err := setGains(d, [3]uint16{uint16(v), uint16(v), uint16(v)}); err != nil {
			return err
		}
		fmt.Printf("RGB gain %d/%d/%d -> %d\n", old[0], old[1], old[2], v)
		return maybeRevert(func() error {
			fmt.Println("restoring RGB gain and color preset")
			if err := setGains(d, old); err != nil {
				return err
			}
			return restorePreset(d, preset.Cur)
		})
	})
}

// adjustSteps is the interactive scale, brightest first: the real backlight
// down to its floor, then the digital gain.
func adjustSteps() []hwLevel {
	var s []hwLevel
	for b := 100; b >= 0; b -= 5 {
		s = append(s, hwLevel{Backlight: uint16(b), GainPercent: 100})
	}
	for _, g := range []float64{90, 80, 70, 60, 50, 40, 35, 30, 25, 20, 16, 12, 10, 8, 6, 4} {
		s = append(s, hwLevel{GainPercent: g})
	}
	return s
}

func nearestStep(steps []hwLevel, l hwLevel) int {
	best, bestD := 0, math.Inf(1)
	for i, s := range steps {
		d := math.Abs(float64(s.Backlight)-float64(l.Backlight)) + math.Abs(s.GainPercent-l.GainPercent)
		if d < bestD {
			best, bestD = i, d
		}
	}
	return best
}

// cmdAdjust is an interactive slider: Up/Down (or k/j, +/-) move, Enter
// keeps, q or Esc puts back what was there at the start.
func cmdAdjust() error {
	fd := int(os.Stdin.Fd())
	old, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return errors.New("adjust needs an interactive terminal")
	}
	return withDisplay(func(m monitor.Monitor, d *ddc.Display) error {
		start, err := currentLevel(m, d)
		if err != nil {
			return err
		}
		steps := adjustSteps()
		i := nearestStep(steps, start)

		raw := *old
		raw.Lflag &^= unix.ICANON | unix.ECHO
		raw.Cc[unix.VMIN], raw.Cc[unix.VTIME] = 1, 0
		if err := unix.IoctlSetTermios(fd, unix.TCSETS, &raw); err != nil {
			return err
		}
		defer unix.IoctlSetTermios(fd, unix.TCSETS, old)
		sigs := make(chan os.Signal, 1)
		signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)
		defer signal.Stop(sigs)
		keys := make(chan byte, 16)
		go func() {
			b := make([]byte, 1)
			for {
				if n, err := os.Stdin.Read(b); err != nil || n == 0 {
					close(keys)
					return
				}
				keys <- b[0]
			}
		}()

		fmt.Println("Up/Down or k/j: brighter/darker   Enter: keep   q/Esc: undo and quit")
		show := func() { fmt.Printf("\r\033[K%2d/%d  %s", i+1, len(steps), steps[i]) }
		show()
		undo := func() error {
			fmt.Printf("\r\033[Krestoring %s\n", start)
			return applyLevel(m, d, start)
		}
		for {
			var k byte
			var ok bool
			select {
			case <-sigs:
				return undo()
			case k, ok = <-keys:
				if !ok {
					return undo()
				}
			}
			next := i
			switch k {
			case '\n', '\r':
				fmt.Printf("\r\033[Kkept %s\n", steps[i])
				return nil
			case 'q':
				return undo()
			case 'k', '+', '=':
				next = i - 1
			case 'j', '-':
				next = i + 1
			case 0x1b: // Esc, or the start of an arrow-key sequence
				select {
				case k2 := <-keys:
					if k2 == '[' {
						switch <-keys {
						case 'A':
							next = i - 1
						case 'B':
							next = i + 1
						}
					}
				case <-time.After(50 * time.Millisecond):
					return undo()
				}
			}
			if next < 0 || next >= len(steps) || next == i {
				continue
			}
			i = next
			show()
			if err := applyLevel(m, d, steps[i]); err != nil {
				fmt.Println()
				return errors.Join(err, undo())
			}
			// A step takes ~0.5 s. Drop movement keys that queued up meanwhile
			// (a held key), so releasing it stops at once instead of
			// overshooting. Enter and q are still honoured.
			for drained := false; !drained; {
				select {
				case k, ok := <-keys:
					switch {
					case !ok:
						return undo()
					case k == '\n' || k == '\r':
						fmt.Printf("\r\033[Kkept %s\n", steps[i])
						return nil
					case k == 'q':
						return undo()
					}
				default:
					drained = true
				}
			}
		}
	})
}

func cmdReset() error {
	m, err := findMonitor()
	if err != nil {
		return err
	}
	var errs []error
	b, err := loadBaseline(m.Serial)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		fmt.Println("no baseline saved; monitor settings left as they are")
	case err != nil:
		errs = append(errs, err)
	default:
		errs = append(errs, withDisplay(func(_ monitor.Monitor, d *ddc.Display) error {
			// Gains first: writing any gain flips the preset to User, so the
			// preset (0x14) and picture mode (0x15) are restored last.
			for _, code := range []byte{0x10, 0x12, 0x16, 0x18, 0x1A, 0x87, 0x15, 0x14} {
				want, ok := b.Values[fmt.Sprintf("0x%02X", code)]
				if !ok {
					continue
				}
				if code == 0x14 {
					if err := restorePreset(d, want); err != nil {
						return err
					}
					continue
				}
				cur, err := d.GetVCP(code)
				if err != nil {
					return err
				}
				if cur.Cur == want {
					continue
				}
				fmt.Printf("0x%02X %s %d -> %d\n", code, codeName(code), cur.Cur, want)
				if err := d.SetVCPVerified(code, want); err != nil {
					return err
				}
			}
			return nil
		}))
	}
	cleared, err := clearSoft(m.Serial, m.Connector)
	if cleared {
		fmt.Println("software dim cleared")
	}
	return errors.Join(append(errs, err)...)
}
