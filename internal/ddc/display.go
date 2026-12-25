package ddc

import (
	"errors"
	"fmt"
	"time"
)

// Display issues MCCS commands over a Transport, with the inter-command
// spacing and retries that real monitors need.
type Display struct {
	T    Transport
	last time.Time
}

// MCCS asks hosts to leave 50 ms between commands.
const cmdGap = 50 * time.Millisecond

func (d *Display) pace() {
	if wait := cmdGap - time.Since(d.last); wait > 0 {
		time.Sleep(wait)
	}
}

func (d *Display) done() { d.last = time.Now() }

func retryable(err error) bool {
	return err != nil && !errors.Is(err, ErrUnsupported)
}

// retryDelays is the backoff between attempts. The 28MQ780 answers garbage
// for several hundred ms after a color preset change, so the total wait is
// about 1.5 s.
var retryDelays = []time.Duration{
	40 * time.Millisecond, 100 * time.Millisecond, 200 * time.Millisecond,
	400 * time.Millisecond, 800 * time.Millisecond,
}

// GetVCP reads one VCP feature.
func (d *Display) GetVCP(code byte) (VCPValue, error) {
	var lastErr error
	for i := 0; ; i++ {
		d.pace()
		r, err := d.T.Query(GetVCPRequest(code), GetVCPReplyLen)
		d.done()
		if err == nil {
			var v VCPValue
			v, err = ParseGetVCPReply(code, r)
			if err == nil {
				return v, nil
			}
		}
		if !retryable(err) {
			return VCPValue{}, err
		}
		lastErr = err
		if i == len(retryDelays) {
			break
		}
		time.Sleep(retryDelays[i])
	}
	return VCPValue{}, fmt.Errorf("get VCP 0x%02X: %w", code, lastErr)
}

// SetVCP writes one VCP feature. Callers decide which codes are safe.
func (d *Display) SetVCP(code byte, v uint16) error {
	d.pace()
	err := d.T.Write(SetVCPRequest(code, v))
	d.done()
	if err != nil {
		return fmt.Errorf("set VCP 0x%02X=%d: %w", code, v, err)
	}
	return nil
}

// Write is one VCP code and the value to give it.
type Write struct {
	Code  byte
	Value uint16
}

// writeRounds bounds how often a dropped write is re-sent.
const writeRounds = 4

// SetVCPsVerified writes all features back-to-back, waits settle, reads each
// back, and re-sends only the ones that did not take. On the 28MQ780 a Set
// VCP is sometimes silently dropped, and for ~300 ms after a write the
// bridge answers reads with garbage (see "How it got there" in README.md), so
// a single write plus a single read-back is not reliable.
func (d *Display) SetVCPsVerified(settle time.Duration, ws ...Write) error {
	pending := ws
	for round := 0; round < writeRounds && len(pending) > 0; round++ {
		for _, w := range pending {
			if err := d.SetVCP(w.Code, w.Value); err != nil {
				return err
			}
		}
		time.Sleep(settle)
		var still []Write
		for _, w := range pending {
			got, err := d.GetVCP(w.Code)
			if err != nil {
				return fmt.Errorf("read back VCP 0x%02X: %w", w.Code, err)
			}
			if got.Cur != w.Value {
				still = append(still, w)
			}
		}
		pending = still
	}
	if len(pending) > 0 {
		w := pending[0]
		return fmt.Errorf("VCP 0x%02X did not take value %d after %d attempts", w.Code, w.Value, writeRounds)
	}
	return nil
}

// SetVCPVerified writes one feature and makes sure it took.
func (d *Display) SetVCPVerified(code byte, v uint16) error {
	return d.SetVCPsVerified(150*time.Millisecond, Write{code, v})
}

// Capabilities reads the full MCCS capability string.
func (d *Display) Capabilities() (string, error) {
	var out []byte
	var off uint16
	for range 64 { // 64*32 bytes is far beyond any real string
		var data []byte
		var err error
		for i := 0; ; i++ {
			d.pace()
			var r []byte
			r, err = d.T.Query(CapsRequest(off), CapsReplyMax)
			d.done()
			if err == nil {
				data, err = ParseCapsReply(off, r)
			}
			if err == nil || i == len(retryDelays) {
				break
			}
			time.Sleep(retryDelays[i])
		}
		if err != nil {
			return "", fmt.Errorf("capabilities at offset %d: %w", off, err)
		}
		if len(data) == 0 {
			break
		}
		out = append(out, data...)
		off += uint16(len(data))
	}
	// Some displays pad with NUL or 0xFF after the closing parenthesis.
	for len(out) > 0 && (out[len(out)-1] == 0 || out[len(out)-1] == 0xFF) {
		out = out[:len(out)-1]
	}
	return string(out), nil
}
