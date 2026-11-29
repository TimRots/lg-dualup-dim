// Package mutter drives the GNOME Mutter DisplayConfig D-Bus API to dim an
// output in software through its per-CRTC gamma LUT (GetCrtcGamma /
// SetCrtcGamma).
//
// SetOutputCTM also exists on the bus, but on Mutter 51 it is accepted and
// never reaches the KMS CTM property (docs step 12), so it is not used.
package mutter

import (
	"fmt"
	"math"

	"github.com/godbus/dbus/v5"
)

const (
	dest  = "org.gnome.Mutter.DisplayConfig"
	path  = "/org/gnome/Mutter/DisplayConfig"
	iface = "org.gnome.Mutter.DisplayConfig"
)

// Client is a session-bus connection to Mutter.
type Client struct {
	conn *dbus.Conn
	obj  dbus.BusObject
}

// Connect opens the session bus. It must run as the logged-in user, not root.
func Connect() (*Client, error) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, fmt.Errorf("session bus: %w", err)
	}
	return &Client{conn: conn, obj: conn.Object(dest, path)}, nil
}

func (c *Client) Close() error { return c.conn.Close() }

// Conn exposes the bus connection for signal subscriptions.
func (c *Client) Conn() *dbus.Conn { return c.conn }

type crtc struct {
	ID         uint32
	WinsysID   int64
	X, Y, W, H int32
	Mode       int32
	Transform  uint32
	Transforms []uint32
	Props      map[string]dbus.Variant
}

type output struct {
	ID            uint32
	WinsysID      int64
	CurrentCRTC   int32
	PossibleCRTCs []uint32
	Name          string
	Modes         []uint32
	Clones        []uint32
	Props         map[string]dbus.Variant
}

type mode struct {
	ID       uint32
	WinsysID int64
	W, H     uint32
	Refresh  float64
	Flags    uint32
}

// Target identifies an output and its CRTC in one resource generation.
// Mutter rejects calls whose serial is stale, so look it up right before use.
type Target struct {
	Serial uint32
	CRTC   uint32
	Output uint32
}

// Find looks up the output named connector (e.g. "DP-1").
func (c *Client) Find(connector string) (Target, error) {
	var (
		serial     uint32
		crtcs      []crtc
		outputs    []output
		modes      []mode
		maxW, maxH int32
	)
	err := c.obj.Call(iface+".GetResources", 0).Store(&serial, &crtcs, &outputs, &modes, &maxW, &maxH)
	if err != nil {
		return Target{}, fmt.Errorf("GetResources: %w", err)
	}
	for _, o := range outputs {
		if o.Name != connector {
			continue
		}
		if o.CurrentCRTC < 0 {
			return Target{}, fmt.Errorf("output %s is not driving a CRTC (display off?)", connector)
		}
		return Target{Serial: serial, CRTC: uint32(o.CurrentCRTC), Output: o.ID}, nil
	}
	return Target{}, fmt.Errorf("Mutter has no output named %s", connector)
}

// Gamma returns the CRTC's current gamma LUT.
func (c *Client) Gamma(t Target) (r, g, b []uint16, err error) {
	err = c.obj.Call(iface+".GetCrtcGamma", 0, t.Serial, t.CRTC).Store(&r, &g, &b)
	if err != nil {
		err = fmt.Errorf("GetCrtcGamma: %w", err)
	}
	return
}

// SetGamma replaces the CRTC's gamma LUT.
func (c *Client) SetGamma(t Target, r, g, b []uint16) error {
	if err := c.obj.Call(iface+".SetCrtcGamma", 0, t.Serial, t.CRTC, r, g, b).Err; err != nil {
		return fmt.Errorf("SetCrtcGamma: %w", err)
	}
	return nil
}

// ScaleRamp multiplies every entry of an existing ramp by s, which keeps
// whatever the ramp already does (for example Night Light's white point).
func ScaleRamp(in []uint16, s float64) []uint16 {
	out := make([]uint16, len(in))
	for i, v := range in {
		out[i] = uint16(math.Round(min(max(float64(v)*s, 0), 65535)))
	}
	return out
}
