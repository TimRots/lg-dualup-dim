package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strconv"

	"github.com/TimRots/lg-dualup-dim/internal/ddc"
	"github.com/TimRots/lg-dualup-dim/internal/monitor"
	"github.com/TimRots/lg-dualup-dim/internal/mutter"
)

// One "level" scale, 0..100, for the GNOME panel slider and scripts:
//
//	100 .. 50  real backlight 100 .. 0 (gain at baseline)
//	 50 ..  0  backlight 0, gain 100% .. minGainPercent (below the OSD minimum)
//
// The GNOME extension repeats this mapping for its live label; keep both in
// sync (gnome-extension/lgdim@lgdim.local/extension.js, levelText).
const levelFloor = 50.0

func levelToHW(l float64) hwLevel {
	l = min(max(l, 0), 100)
	if l >= levelFloor {
		return hwLevel{Backlight: uint16(math.Round((l - levelFloor) * 2)), GainPercent: 100}
	}
	return hwLevel{GainPercent: minGainPercent + l/levelFloor*(100-minGainPercent)}
}

// hwToLevel goes by the gain when h is off the scale (see offScale).
func hwToLevel(h hwLevel) float64 {
	if h.GainPercent < 100 {
		return max(0, (h.GainPercent-minGainPercent)/(100-minGainPercent)*levelFloor)
	}
	return levelFloor + float64(h.Backlight)/2
}

func cmdLevel(args []string) error {
	if len(args) > 1 {
		return errors.New("usage: level [0..100]   (50 = OSD minimum, below 50 = below it)")
	}
	return withDisplay(func(m monitor.Monitor, d *ddc.Display) error {
		prev, err := currentLevel(m, d)
		if err != nil {
			return err
		}
		if len(args) == 0 {
			fmt.Printf("%.0f  %s\n", hwToLevel(prev), prev)
			return nil
		}
		l, err := strconv.ParseFloat(args[0], 64)
		if err != nil || l < 0 || l > 100 {
			return fmt.Errorf("level must be 0..100, got %q", args[0])
		}
		h := levelToHW(l)
		if err := applyLevel(m, d, h); err != nil {
			return err
		}
		fmt.Printf("level %.0f: %s\n", l, h)
		return maybeRevert(func() error {
			fmt.Printf("restoring %s\n", prev)
			return applyLevel(m, d, prev)
		})
	})
}

// mode is a named preset shown in the panel menu.
type mode struct {
	Name  string  `json:"name"`
	Level float64 `json:"level"`
}

var defaultModes = []mode{
	{"Reading", 65}, // backlight 30
	{"Normal", 50},  // OSD minimum, where this monitor started
	{"Evening", 35}, // gain ~71%
	{"Night", 20},   // gain ~42%
	{"Dark room", 8},
}

func modesPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "lgdim", "modes.json"), nil
}

// loadModes reads ~/.config/lgdim/modes.json, or returns the defaults.
func loadModes() ([]mode, error) {
	p, err := modesPath()
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return defaultModes, nil
	}
	if err != nil {
		return nil, err
	}
	var ms []mode
	if err := json.Unmarshal(raw, &ms); err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	for _, m := range ms {
		if m.Name == "" || m.Level < 0 || m.Level > 100 {
			return nil, fmt.Errorf("%s: bad mode %+v (need a name and level 0..100)", p, m)
		}
	}
	return ms, nil
}

func cmdModes(args []string) error {
	ms, err := loadModes()
	if err != nil {
		return err
	}
	if len(args) == 1 && args[0] == "--json" {
		return json.NewEncoder(os.Stdout).Encode(ms)
	}
	p, _ := modesPath()
	fmt.Printf("modes (edit %s to change):\n", p)
	for _, m := range ms {
		fmt.Printf("  %-12s level %3.0f  %s\n", m.Name, m.Level, levelToHW(m.Level))
	}
	return nil
}

func cmdMode(args []string) error {
	if len(args) != 1 {
		return errors.New(`usage: mode <name>   (see "lgdim modes")`)
	}
	ms, err := loadModes()
	if err != nil {
		return err
	}
	for _, m := range ms {
		if m.Name == args[0] {
			return cmdLevel([]string{strconv.FormatFloat(m.Level, 'f', -1, 64)})
		}
	}
	return fmt.Errorf("no mode named %q (see \"lgdim modes\")", args[0])
}

// stateJSON is what the GNOME extension reads.
type stateJSON struct {
	Serial      string  `json:"serial"`
	Connector   string  `json:"connector"`
	Level       float64 `json:"level"`
	Backlight   uint16  `json:"backlight"`
	GainPercent float64 `json:"gain_percent"`
	Description string  `json:"description"`
	Mode        string  `json:"mode"` // name of the mode at this level, or ""
	Soft        struct {
		Percent float64 `json:"percent"`
		Active  bool    `json:"active"` // false if Night Light etc. replaced our LUT
		Error   string  `json:"error,omitempty"`
	} `json:"soft"`
}

func cmdState(args []string) error {
	if len(args) > 1 || (len(args) == 1 && args[0] != "--json") {
		return errors.New("usage: state [--json]")
	}
	var s stateJSON
	var offScale bool
	err := withDisplay(func(m monitor.Monitor, d *ddc.Display) error {
		h, err := currentLevel(m, d)
		if err != nil {
			return err
		}
		s.Serial, s.Connector = m.Serial, m.Connector
		s.Level = math.Round(hwToLevel(h)*10) / 10
		s.Backlight, s.GainPercent = h.Backlight, math.Round(h.GainPercent*10)/10
		s.Description = h.String()
		offScale = h.offScale()
		return nil
	})
	if err != nil {
		return err
	}
	if ms, err := loadModes(); err == nil && !offScale {
		for _, m := range ms {
			if math.Abs(m.Level-s.Level) < 1 {
				s.Mode = m.Name
			}
		}
	}
	s.Soft.Percent = 100
	if st, err := loadState(s.Serial); err != nil {
		s.Soft.Error = err.Error()
	} else if st.Percent < 100 && st.Applied != nil {
		s.Soft.Percent = st.Percent
		s.Soft.Active, err = softStillApplied(s.Connector, *st.Applied)
		if err != nil {
			s.Soft.Error = err.Error()
		}
	}
	if len(args) == 1 {
		return json.NewEncoder(os.Stdout).Encode(s)
	}
	fmt.Printf("level %.0f (%s)", s.Level, s.Description)
	if s.Mode != "" {
		fmt.Printf(", mode %s", s.Mode)
	}
	fmt.Println()
	switch {
	case s.Soft.Active:
		fmt.Printf("software dim %.0f%% active\n", s.Soft.Percent)
	case s.Soft.Percent < 100:
		fmt.Printf("software dim %.0f%% set but replaced by GNOME (run \"lgdim soft %.0f\" again)\n", s.Soft.Percent, s.Soft.Percent)
	}
	return nil
}

// softStillApplied reports whether the LUT on screen is still the one
// "soft" set.
func softStillApplied(connector string, applied lut) (bool, error) {
	c, err := mutter.Connect()
	if err != nil {
		return false, err
	}
	defer c.Close()
	t, err := c.Find(connector)
	if err != nil {
		return false, err
	}
	r, g, b, err := c.Gamma(t)
	if err != nil {
		return false, err
	}
	return lut{r, g, b}.equal(applied), nil
}
