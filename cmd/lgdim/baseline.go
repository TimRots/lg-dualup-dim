package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/TimRots/lg-dualup-dim/internal/ddc"
	"github.com/TimRots/lg-dualup-dim/internal/monitor"
)

// baselineCodes are snapshotted before lgdim first writes to a monitor, so
// "lgdim reset" can put the monitor back exactly as it was found.
var baselineCodes = []byte{0x10, 0x12, 0x14, 0x15, 0x16, 0x18, 0x1A, 0x87}

type baseline struct {
	Serial string            `json:"serial"`
	Values map[string]uint16 `json:"values"` // "0x12" -> 32
}

func baselinePath(serial string) (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "lgdim", "baseline-"+serial+".json"), nil
}

func loadBaseline(serial string) (*baseline, error) {
	p, err := baselinePath(serial)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var b baseline
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	return &b, nil
}

// ensureBaseline writes the snapshot file once, before the first write.
func ensureBaseline(m monitor.Monitor, d *ddc.Display) error {
	if _, err := loadBaseline(m.Serial); err == nil {
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	b := baseline{Serial: m.Serial, Values: map[string]uint16{}}
	for _, c := range baselineCodes {
		v, err := d.GetVCP(c)
		if errors.Is(err, ddc.ErrUnsupported) {
			continue
		}
		if err != nil {
			return fmt.Errorf("baseline snapshot: %w", err)
		}
		b.Values[fmt.Sprintf("0x%02X", c)] = v.Cur
	}
	p, _ := baselinePath(m.Serial)
	raw, _ := json.MarshalIndent(b, "", "  ")
	if err := writeFileAtomic(p, append(raw, '\n')); err != nil {
		return err
	}
	// Not stdout: "state --json" can be the command that gets here first.
	fmt.Fprintf(os.Stderr, "saved baseline to %s\n", p)
	return nil
}
