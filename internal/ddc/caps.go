package ddc

import (
	"fmt"
	"strconv"
	"strings"
)

// VCPCaps maps each advertised VCP code to its permitted values. A nil slice
// means the code is continuous (any value up to the reported max).
type VCPCaps map[byte][]uint16

// ParseVCPCaps extracts the vcp(...) section of an MCCS capability string,
// e.g. "vcp(10 12 14(05 08 0B) 60(11 12))".
func ParseVCPCaps(caps string) (VCPCaps, error) {
	i := strings.Index(caps, "vcp(")
	if i < 0 {
		return nil, fmt.Errorf("no vcp() section in capability string")
	}
	s := caps[i+4:]
	out := VCPCaps{}
	var last int = -1
	for pos := 0; pos < len(s); {
		switch c := s[pos]; {
		case c == ' ':
			pos++
		case c == ')':
			return out, nil
		case c == '(':
			end := strings.IndexByte(s[pos:], ')')
			if end < 0 || last < 0 {
				return nil, fmt.Errorf("bad value list at %q", s[pos:])
			}
			vals := []uint16{}
			for _, f := range strings.Fields(s[pos+1 : pos+end]) {
				v, err := strconv.ParseUint(f, 16, 16)
				if err != nil {
					return nil, fmt.Errorf("bad value %q for VCP 0x%02X", f, last)
				}
				vals = append(vals, uint16(v))
			}
			out[byte(last)] = vals
			pos += end + 1
		default:
			if pos+2 > len(s) {
				return nil, fmt.Errorf("truncated vcp() section")
			}
			v, err := strconv.ParseUint(s[pos:pos+2], 16, 8)
			if err != nil {
				return nil, fmt.Errorf("bad VCP code %q", s[pos:pos+2])
			}
			last = int(v)
			out[byte(v)] = nil
			pos += 2
		}
	}
	return nil, fmt.Errorf("unterminated vcp() section")
}
