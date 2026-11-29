package ddc

import (
	"bytes"
	"encoding/hex"
	"errors"
	"slices"
	"testing"
)

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRequests(t *testing.T) {
	// chk = 0x6E ^ 0x51 ^ 0x82 ^ 0x01 ^ 0x10 = 0xAC
	if got, want := GetVCPRequest(0x10), []byte{0x51, 0x82, 0x01, 0x10, 0xAC}; !bytes.Equal(got, want) {
		t.Errorf("GetVCPRequest = % x, want % x", got, want)
	}
	// 0x6E^0x51^0x84^0x03^0x12^0x00^0x20 = 0x8A
	if got, want := SetVCPRequest(0x12, 32), []byte{0x51, 0x84, 0x03, 0x12, 0x00, 0x20, 0x8A}; !bytes.Equal(got, want) {
		t.Errorf("SetVCPRequest = % x, want % x", got, want)
	}
}

// Replies captured from a real 28MQ780 over I2C.
func TestParseGetVCPReply(t *testing.T) {
	cases := []struct {
		code     byte
		raw      string
		max, cur uint16
		typ      byte
	}{
		{0x10, "6e880200100000640000c0", 100, 0, 0},
		{0x12, "6e880200120000640020e2", 100, 32, 0},
		{0xC9, "6e880200c901ffff03037c", 0xFFFF, 0x0303, 1},
		{0xDF, "6e880200df0100ff020196", 0xFF, 0x0201, 1},
	}
	for _, c := range cases {
		v, err := ParseGetVCPReply(c.code, unhex(t, c.raw))
		if err != nil {
			t.Fatalf("0x%02X: %v", c.code, err)
		}
		if v.Max != c.max || v.Cur != c.cur || v.Type != c.typ {
			t.Errorf("0x%02X: got %+v", c.code, v)
		}
	}
}

func TestParseGetVCPReplyErrors(t *testing.T) {
	good := "6e880200120000640020e2"
	if _, err := ParseGetVCPReply(0x10, unhex(t, good)); err == nil {
		t.Error("mismatched code accepted")
	}
	bad := unhex(t, good)
	bad[10] ^= 1
	if _, err := ParseGetVCPReply(0x12, bad); !errors.Is(err, ErrChecksum) {
		t.Errorf("bad checksum: %v", err)
	}
	// result code 1 = unsupported (0xAA reply from the 28MQ780)
	if _, err := ParseGetVCPReply(0xAA, unhex(t, "6e880201aa01ffff00001e")); !errors.Is(err, ErrUnsupported) {
		t.Errorf("unsupported: %v", err)
	}
	if _, err := ParseGetVCPReply(0x10, []byte{0x6e, 0x80, 0xbe}); !errors.Is(err, ErrNullReply) {
		t.Errorf("null: %v", err)
	}
	if _, err := ParseGetVCPReply(0x10, make([]byte, 11)); err == nil {
		t.Error("all-zero buffer accepted")
	}
}

func TestParseVCPCaps(t *testing.T) {
	caps := "(prot(monitor)type(lcd)model(MQ780)cmds(01 02 03 0C E3 F3)vcp(02 04 05 08 10 12 14(05 08 0B ) 16 18 1A 52 60(11 12 0F 10 ) AC AE B2 B6 C0 C6 C8 C9 D6(01 04) DF 62 8D F4 F5(01 02 03 04) F6(00 01 02) 4D 4E 4F 15(01 06 11 13 14 15 18 19 20 22 23 24 28 29 32 48) F7(00 01 02 03) F8(00 01) F9 EF FA(00 01) FD(00 01) FE(00 01 02) FF)mccs_ver(2.1)mswhql(1))"
	m, err := ParseVCPCaps(caps)
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := m[0x10]; !ok || v != nil {
		t.Errorf("0x10 = %v, %v", v, ok)
	}
	if !slices.Equal(m[0x14], []uint16{5, 8, 0x0B}) {
		t.Errorf("0x14 = %v", m[0x14])
	}
	if len(m[0x15]) != 16 {
		t.Errorf("0x15 = %v", m[0x15])
	}
	if _, ok := m[0x6C]; ok {
		t.Error("0x6C should not be advertised")
	}
	if _, ok := m[0xFF]; !ok {
		t.Error("0xFF missing")
	}
}

type fakeTransport struct {
	replies [][]byte
	writes  [][]byte
}

func (f *fakeTransport) Name() string { return "fake" }
func (f *fakeTransport) Close() error { return nil }
func (f *fakeTransport) Write(r []byte) error {
	f.writes = append(f.writes, slices.Clone(r))
	return nil
}
func (f *fakeTransport) Query(r []byte, n int) ([]byte, error) {
	f.writes = append(f.writes, slices.Clone(r))
	out := f.replies[0]
	f.replies = f.replies[1:]
	return out, nil
}

func TestGetVCPRetriesNull(t *testing.T) {
	ft := &fakeTransport{replies: [][]byte{
		{0x6e, 0x80, 0xbe},
		unhex(t, "6e880200120000640020e2"),
	}}
	d := &Display{T: ft}
	v, err := d.GetVCP(0x12)
	if err != nil || v.Cur != 32 {
		t.Fatalf("got %+v, %v", v, err)
	}
	if len(ft.writes) != 2 {
		t.Errorf("writes = %d, want 2", len(ft.writes))
	}
}

func TestSetVCPsVerifiedResendsDroppedWrite(t *testing.T) {
	ft := &fakeTransport{replies: [][]byte{
		unhex(t, "6e880200120000640020e2"), // round 1 read-back: still 32, write was dropped
		unhex(t, "6e8802001200006400109e"), // round 2 read-back: 16
	}}
	// fix up the second reply's checksum rather than hand-computing it
	r := ft.replies[1]
	r[10] = xor(replySeed, r[:10])
	d := &Display{T: ft}
	if err := d.SetVCPsVerified(0, Write{0x12, 16}); err != nil {
		t.Fatal(err)
	}
	sets := 0
	for _, w := range ft.writes {
		if w[2] == opSetVCP {
			sets++
		}
	}
	if sets != 2 {
		t.Errorf("Set VCP sent %d times, want 2", sets)
	}
}

func TestSetVCPsVerifiedGivesUp(t *testing.T) {
	stale := unhex(t, "6e880200120000640020e2")
	ft := &fakeTransport{}
	for range writeRounds {
		ft.replies = append(ft.replies, stale)
	}
	d := &Display{T: ft}
	if err := d.SetVCPsVerified(0, Write{0x12, 16}); err == nil {
		t.Fatal("expected an error when the value never takes")
	}
}
