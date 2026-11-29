package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/TimRots/lg-dualup-dim/internal/mutter"
)

// Software dimming through Mutter's gamma LUT. Opt-in and one-shot: Mutter
// replaces the LUT whenever Night Light changes temperature, on hotplug,
// mode change and resume, which undoes this dim. Re-applying in a loop was
// tried and makes the screen flash during every Night Light fade (docs
// step 13), so there is no watcher.

// displayGamma turns a requested luminance fraction into a signal-space LUT
// scale: luminance ~ signal^2.2, so scaling the signal by s scales every
// luminance by s^2.2.
const displayGamma = 2.2

// lut is one gamma LUT as Mutter reports it.
type lut struct {
	R []uint16 `json:"r"`
	G []uint16 `json:"g"`
	B []uint16 `json:"b"`
}

func (a lut) equal(b lut) bool {
	return slices.Equal(a.R, b.R) && slices.Equal(a.G, b.G) && slices.Equal(a.B, b.B)
}

func (a lut) scaled(s float64) lut {
	return lut{mutter.ScaleRamp(a.R, s), mutter.ScaleRamp(a.G, s), mutter.ScaleRamp(a.B, s)}
}

// softState remembers Mutter's own LUT (Base) and the one we set (Applied),
// so re-running "soft" scales Mutter's LUT and not our already-scaled one.
type softState struct {
	Serial  string  `json:"serial"`
	Percent float64 `json:"percent"` // 100 = no software dim
	Base    *lut    `json:"base,omitempty"`
	Applied *lut    `json:"applied,omitempty"`
}

func statePath(serial string) (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "lgdim", "soft-"+serial+".json"), nil
}

func loadState(serial string) (softState, error) {
	st := softState{Serial: serial, Percent: 100}
	p, err := statePath(serial)
	if err != nil {
		return st, err
	}
	raw, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return st, fmt.Errorf("%s: %w", p, err)
	}
	return st, nil
}

func saveState(st softState) error {
	p, err := statePath(st.Serial)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// applySoftware makes the CRTC LUT equal Base*scale(st.Percent). If the
// current LUT is not the one we last applied, Mutter has replaced it and the
// current LUT becomes the new Base.
func applySoftware(c *mutter.Client, connector string, st *softState) error {
	t, err := c.Find(connector)
	if err != nil {
		return err
	}
	r, g, b, err := c.Gamma(t)
	if err != nil {
		return err
	}
	cur := lut{r, g, b}
	if st.Base == nil || st.Applied == nil || !cur.equal(*st.Applied) {
		st.Base = &cur
	}
	want := st.Base.scaled(math.Pow(st.Percent/100, 1/displayGamma))
	st.Applied = &want
	if cur.equal(want) {
		return nil
	}
	return c.SetGamma(t, want.R, want.G, want.B)
}

func cmdSoft(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: soft <percent>   (1..100, 100 = off)")
	}
	pct, err := strconv.ParseFloat(args[0], 64)
	if err != nil || pct < 1 || pct > 100 {
		return fmt.Errorf("percent must be 1..100, got %q", args[0])
	}
	m, err := findMonitor()
	if err != nil {
		return err
	}
	c, err := mutter.Connect()
	if err != nil {
		return err
	}
	defer c.Close()
	st, err := loadState(m.Serial)
	if err != nil {
		return err
	}
	prev := st.Percent
	st.Percent = pct
	if err := applySoftware(c, m.Connector, &st); err != nil {
		return err
	}
	if err := saveState(st); err != nil {
		return err
	}
	fmt.Printf("software dim on %s: %.0f%% light (LUT scale %.3f). Night Light changes, hotplug and resume undo it.\n",
		m.Connector, pct, math.Pow(pct/100, 1/displayGamma))
	return maybeRevert(func() error {
		fmt.Printf("restoring software dim %.0f%%\n", prev)
		st.Percent = prev
		if err := applySoftware(c, m.Connector, &st); err != nil {
			return err
		}
		return saveState(st)
	})
}

// clearSoft gives Mutter its own LUT back if ours is still in place.
func clearSoft(serial, connector string) (bool, error) {
	st, err := loadState(serial)
	if err != nil {
		return false, err
	}
	if st.Percent == 100 && st.Applied == nil {
		return false, nil
	}
	c, err := mutter.Connect()
	if err != nil {
		return false, err
	}
	defer c.Close()
	st.Percent = 100
	if err := applySoftware(c, connector, &st); err != nil {
		return false, err
	}
	st.Base, st.Applied = nil, nil
	return true, saveState(st)
}
