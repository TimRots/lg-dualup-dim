// Package ddc implements VESA DDC/CI (MCCS) message framing and a display
// handle that runs over any byte transport (Linux i2c-dev, or LG's USB HID
// bridge).
package ddc

import (
	"errors"
	"fmt"
)

const (
	// I2CAddr is the 7-bit DDC/CI slave address of the display.
	I2CAddr = 0x37

	hostSrc   = 0x51 // source byte of host->display messages
	dispWrite = 0x6E // display write address (I2CAddr<<1); seeds request checksum
	replySeed = 0x50 // seeds the checksum of display->host replies

	opGetVCP      = 0x01
	opGetVCPReply = 0x02
	opSetVCP      = 0x03
	opCaps        = 0xF3
	opCapsReply   = 0xE3

	// GetVCPReplyLen is the length of a Get VCP reply, from the 0x6E source
	// byte through the checksum.
	GetVCPReplyLen = 11
	// CapsReplyMax is the longest capabilities fragment reply: 6 bytes of
	// framing plus up to 32 bytes of data.
	CapsReplyMax = 38
)

var (
	ErrUnsupported = errors.New("VCP code not supported by display")
	ErrNullReply   = errors.New("display sent a null message (busy)")
	ErrChecksum    = errors.New("reply checksum mismatch")
)

func xor(seed byte, b []byte) byte {
	for _, v := range b {
		seed ^= v
	}
	return seed
}

// request frames payload as a host->display message, excluding the I2C
// address byte: 0x51, 0x80|len, payload..., checksum.
func request(payload []byte) []byte {
	m := make([]byte, 0, len(payload)+3)
	m = append(m, hostSrc, 0x80|byte(len(payload)))
	m = append(m, payload...)
	return append(m, xor(dispWrite, m))
}

// GetVCPRequest returns the frame for "Get VCP Feature".
func GetVCPRequest(code byte) []byte { return request([]byte{opGetVCP, code}) }

// SetVCPRequest returns the frame for "Set VCP Feature".
func SetVCPRequest(code byte, v uint16) []byte {
	return request([]byte{opSetVCP, code, byte(v >> 8), byte(v)})
}

// CapsRequest returns the frame for "Capabilities Request" at offset off.
func CapsRequest(off uint16) []byte {
	return request([]byte{opCaps, byte(off >> 8), byte(off)})
}

// VCPValue is a decoded Get VCP reply.
type VCPValue struct {
	Code byte
	Type byte // 0 = set parameter, 1 = momentary
	Max  uint16
	Cur  uint16
}

func isNull(r []byte) bool {
	return len(r) >= 3 && r[0] == dispWrite && r[1] == 0x80 && r[2] == 0xBE
}

// checkFrame validates the source byte, length and checksum of a reply and
// returns the payload (opcode onward).
func checkFrame(r []byte) ([]byte, error) {
	if isNull(r) {
		return nil, ErrNullReply
	}
	if len(r) < 3 {
		return nil, fmt.Errorf("reply too short (%d bytes)", len(r))
	}
	if r[0] != dispWrite {
		return nil, fmt.Errorf("reply source byte 0x%02X, want 0x6E", r[0])
	}
	n := int(r[1] & 0x7F)
	if r[1]&0x80 == 0 || len(r) < n+3 {
		return nil, fmt.Errorf("reply length byte 0x%02X does not fit %d bytes", r[1], len(r))
	}
	if xor(replySeed, r[:n+2]) != r[n+2] {
		return nil, ErrChecksum
	}
	return r[2 : n+2], nil
}

// ParseGetVCPReply decodes and validates a Get VCP reply for code.
func ParseGetVCPReply(code byte, r []byte) (VCPValue, error) {
	p, err := checkFrame(r)
	if err != nil {
		return VCPValue{}, err
	}
	if len(p) != 8 || p[0] != opGetVCPReply {
		return VCPValue{}, fmt.Errorf("unexpected reply opcode/length % x", p)
	}
	if p[2] != code {
		return VCPValue{}, fmt.Errorf("reply is for VCP 0x%02X, asked 0x%02X", p[2], code)
	}
	switch p[1] {
	case 0:
	case 1:
		return VCPValue{}, ErrUnsupported
	default:
		return VCPValue{}, fmt.Errorf("Get VCP result code %d", p[1])
	}
	return VCPValue{
		Code: code,
		Type: p[3],
		Max:  uint16(p[4])<<8 | uint16(p[5]),
		Cur:  uint16(p[6])<<8 | uint16(p[7]),
	}, nil
}

// ParseCapsReply decodes a capabilities fragment requested at off.
func ParseCapsReply(off uint16, r []byte) ([]byte, error) {
	p, err := checkFrame(r)
	if err != nil {
		return nil, err
	}
	if len(p) < 3 || p[0] != opCapsReply {
		return nil, fmt.Errorf("unexpected caps reply % x", p)
	}
	if got := uint16(p[1])<<8 | uint16(p[2]); got != off {
		return nil, fmt.Errorf("caps reply offset %d, asked %d", got, off)
	}
	return p[3:], nil
}
