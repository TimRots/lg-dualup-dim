package monitor

import (
	"encoding/hex"
	"testing"
)

// Base EDID block of the 28MQ780 (serial number and serial descriptor redacted, checksum adjusted).
const edid28MQ780 = "00ffffffffffff001e6df65b0000000005200104b52f34789e2405af4f42ab250f5054210800d1c06140010101010101010101010101c5bc00a0a04052b030203a00d10b1200001a000000fd003b3d1eb231000a202020202020000000fc004c472053445148440a20202020000000ff005858585858585858585858580a01d3"

func TestParseEDID(t *testing.T) {
	raw, err := hex.DecodeString(edid28MQ780)
	if err != nil {
		t.Fatal(err)
	}
	e, err := ParseEDID(raw)
	if err != nil {
		t.Fatal(err)
	}
	want := EDID{Mfg: "GSM", Product: 0x5BF6, Name: "LG SDQHD", Serial: "XXXXXXXXXXXX"}
	if e != want {
		t.Errorf("got %+v, want %+v", e, want)
	}
	if _, err := ParseEDID(raw[:100]); err == nil {
		t.Error("short EDID accepted")
	}
}

func TestSelect(t *testing.T) {
	ms := []Monitor{{Connector: "DP-1", Serial: "A"}, {Connector: "DP-2", Serial: "B"}}
	if _, err := Select(ms, ""); err == nil {
		t.Error("ambiguous selection accepted")
	}
	if m, err := Select(ms, "B"); err != nil || m.Connector != "DP-2" {
		t.Errorf("by serial: %+v %v", m, err)
	}
	if m, err := Select(ms, "DP-1"); err != nil || m.Serial != "A" {
		t.Errorf("by connector: %+v %v", m, err)
	}
}
