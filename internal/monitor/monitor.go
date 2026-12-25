// Package monitor finds LG monitors and their control channels at runtime by
// matching the EDID serial on each DRM connector with the serial of LG's USB
// HID control device. Bus numbers and connector names are not stable, so
// nothing is hard-coded.
package monitor

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Monitor is one connected LG monitor and the ways to reach it.
type Monitor struct {
	Connector string // DRM connector without the card prefix, e.g. "DP-1"
	Name      string // EDID monitor name descriptor, e.g. "LG SDQHD"
	Serial    string // EDID serial descriptor, e.g. "XXXXXXXXXXXX"
	Product   uint16 // EDID product code, e.g. 0x5BF6
	I2C       string // e.g. "/dev/i2c-11"; empty if the connector has no ddc link
	HIDRaw    string // e.g. "/dev/hidraw3"; empty if no LG HID device matched
}

// EDID holds the fields we need from a base EDID block.
type EDID struct {
	Mfg     string
	Product uint16
	Name    string
	Serial  string
}

// ParseEDID decodes the vendor, product and text descriptors of an EDID.
func ParseEDID(d []byte) (EDID, error) {
	if len(d) < 128 || string(d[:8]) != "\x00\xff\xff\xff\xff\xff\xff\x00" {
		return EDID{}, fmt.Errorf("not an EDID (%d bytes)", len(d))
	}
	m := uint16(d[8])<<8 | uint16(d[9])
	e := EDID{
		Mfg:     string([]byte{byte(m>>10&0x1f) + '@', byte(m>>5&0x1f) + '@', byte(m&0x1f) + '@'}),
		Product: uint16(d[10]) | uint16(d[11])<<8,
	}
	for i := range 4 {
		b := d[54+18*i : 72+18*i]
		if b[0] != 0 || b[1] != 0 {
			continue // detailed timing, not a text descriptor
		}
		text := strings.TrimRight(strings.SplitN(string(b[5:18]), "\n", 2)[0], " ")
		switch b[3] {
		case 0xFC:
			e.Name = text
		case 0xFF:
			e.Serial = text
		}
	}
	return e, nil
}

const lgVendor = "0000043E"

// hidDevices maps HID serial (HID_UNIQ) to /dev/hidrawN for LG control devices.
func hidDevices() map[string]string {
	out := map[string]string{}
	nodes, _ := filepath.Glob("/sys/class/hidraw/hidraw*")
	for _, n := range nodes {
		f, err := os.Open(filepath.Join(n, "device", "uevent"))
		if err != nil {
			continue
		}
		kv := map[string]string{}
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			if k, v, ok := strings.Cut(sc.Text(), "="); ok {
				kv[k] = v
			}
		}
		f.Close()
		// HID_ID=0003:0000043E:00009A39 (bus:vendor:product)
		parts := strings.Split(kv["HID_ID"], ":")
		if len(parts) != 3 || !strings.EqualFold(parts[1], lgVendor) {
			continue
		}
		if !strings.Contains(kv["HID_NAME"], "Monitor Controls") {
			continue
		}
		out[kv["HID_UNIQ"]] = "/dev/" + filepath.Base(n)
	}
	return out
}

// Find returns all connected LG (EDID vendor "GSM") monitors.
func Find() ([]Monitor, error) {
	conns, err := filepath.Glob("/sys/class/drm/card*-*")
	if err != nil {
		return nil, err
	}
	hids := hidDevices()
	var out []Monitor
	for _, c := range conns {
		if st, _ := os.ReadFile(filepath.Join(c, "status")); strings.TrimSpace(string(st)) != "connected" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(c, "edid"))
		if err != nil || len(raw) == 0 {
			continue
		}
		e, err := ParseEDID(raw)
		if err != nil || e.Mfg != "GSM" {
			continue
		}
		m := Monitor{
			Name:    e.Name,
			Serial:  e.Serial,
			Product: e.Product,
			HIDRaw:  hids[e.Serial],
		}
		// "card1-DP-1" -> "DP-1"
		_, m.Connector, _ = strings.Cut(filepath.Base(c), "-")
		if l, err := os.Readlink(filepath.Join(c, "ddc")); err == nil {
			m.I2C = "/dev/" + filepath.Base(l)
		}
		out = append(out, m)
	}
	return out, nil
}

// ErrNoMonitor means that no LG monitor is connected at all.
var ErrNoMonitor = errors.New("no LG monitor found (no connected DRM connector with an LG EDID)")

// Select picks the monitor whose serial or connector matches sel, or the only
// monitor when sel is empty.
func Select(ms []Monitor, sel string) (Monitor, error) {
	if len(ms) == 0 {
		return Monitor{}, ErrNoMonitor
	}
	if sel == "" {
		if len(ms) > 1 {
			return Monitor{}, fmt.Errorf("%d LG monitors found; pick one with -monitor <serial|connector>", len(ms))
		}
		return ms[0], nil
	}
	for _, m := range ms {
		if m.Serial == sel || m.Connector == sel {
			return m, nil
		}
	}
	return Monitor{}, fmt.Errorf("no LG monitor matches %q", sel)
}
