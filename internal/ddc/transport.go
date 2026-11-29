package ddc

import (
	"errors"
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// Transport moves DDC/CI frames between host and display.
type Transport interface {
	// Name describes the transport, e.g. "hid:/dev/hidraw3".
	Name() string
	// Write sends a request that has no reply.
	Write(req []byte) error
	// Query sends a request and returns n reply bytes starting at the 0x6E
	// source byte.
	Query(req []byte, n int) ([]byte, error)
	Close() error
}

var errTimeout = errors.New("timed out waiting for reply")

func pollRead(fd int, buf []byte, timeout time.Duration) (int, error) {
	deadline := time.Now().Add(timeout)
	for {
		left := time.Until(deadline)
		if left <= 0 {
			return 0, errTimeout
		}
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		n, err := unix.Poll(fds, int(left.Milliseconds())+1)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return 0, err
		}
		if n == 0 {
			return 0, errTimeout
		}
		return unix.Read(fd, buf)
	}
}

// ---- Linux i2c-dev -------------------------------------------------------

const i2cSlave = 0x0703 // I2C_SLAVE ioctl

// I2C talks DDC/CI through /dev/i2c-N (needs root or a udev rule).
type I2C struct {
	path string
	fd   int
}

// OpenI2C opens an i2c-dev node and binds it to the DDC/CI address.
func OpenI2C(path string) (*I2C, error) {
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	if err := unix.IoctlSetInt(fd, i2cSlave, I2CAddr); err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("%s: I2C_SLAVE 0x37: %w", path, err)
	}
	return &I2C{path: path, fd: fd}, nil
}

func (t *I2C) Name() string { return "i2c:" + t.path }
func (t *I2C) Close() error { return unix.Close(t.fd) }

func (t *I2C) Write(req []byte) error {
	_, err := unix.Write(t.fd, req)
	return err
}

func (t *I2C) Query(req []byte, n int) ([]byte, error) {
	if err := t.Write(req); err != nil {
		return nil, err
	}
	time.Sleep(50 * time.Millisecond) // MCCS: display may take 40 ms to reply
	buf := make([]byte, n)
	m, err := unix.Read(t.fd, buf)
	if err != nil {
		return nil, err
	}
	return buf[:m], nil
}

// ---- LG USB HID bridge ---------------------------------------------------
//
// LG monitors expose "LG Monitor Controls" (VID 0x043E) with one vendor
// collection (usage page 0xFF00) of unnumbered 64-byte reports. Each output
// report carries an 8-byte header and then a plain DDC/CI frame:
//
//	08 01 55 03 <len> 00 03 37 <frame>   write <len> bytes to I2C 0x37
//	08 02 55 04 <n>   00 0b 37 <frame>   read <n> reply bytes from 0x37
//
// The input report that answers the read is
//
//	<4+n> 02 55 00 <n reply bytes starting with 0x6E>
//
// Reverse engineered from the monitor; see "How it got there" in README.md.

const hidReportLen = 64

// HID talks DDC/CI through LG's USB HID bridge on /dev/hidrawN.
type HID struct {
	path string
	fd   int
}

// OpenHID opens a hidraw node.
func OpenHID(path string) (*HID, error) {
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return &HID{path: path, fd: fd}, nil
}

func (t *HID) Name() string { return "hid:" + t.path }
func (t *HID) Close() error { return unix.Close(t.fd) }

func (t *HID) send(hdr [8]byte, frame []byte) error {
	if 8+len(frame) > hidReportLen {
		return fmt.Errorf("frame of %d bytes does not fit a HID report", len(frame))
	}
	// Byte 0 is the report number. The device has no numbered reports, so it
	// is 0 and the kernel strips it; the 64 bytes after it go on the wire.
	buf := make([]byte, 1+hidReportLen)
	copy(buf[1:], hdr[:])
	copy(buf[9:], frame)
	_, err := unix.Write(t.fd, buf)
	return err
}

// drain discards stale input reports so a reply is not matched to the
// wrong request.
func (t *HID) drain() {
	buf := make([]byte, hidReportLen)
	for {
		if _, err := pollRead(t.fd, buf, time.Millisecond); err != nil {
			return
		}
	}
}

func (t *HID) Write(req []byte) error {
	return t.send([8]byte{0x08, 0x01, 0x55, 0x03, byte(len(req)), 0x00, 0x03, I2CAddr}, req)
}

func (t *HID) Query(req []byte, n int) ([]byte, error) {
	if n > hidReportLen-4 {
		return nil, fmt.Errorf("reply of %d bytes does not fit a HID report", n)
	}
	t.drain()
	if err := t.Write(req); err != nil {
		return nil, err
	}
	if err := t.send([8]byte{0x08, 0x02, 0x55, 0x04, byte(n), 0x00, 0x0b, I2CAddr}, req); err != nil {
		return nil, err
	}
	buf := make([]byte, hidReportLen)
	m, err := pollRead(t.fd, buf, 500*time.Millisecond)
	if err != nil {
		return nil, err
	}
	buf = buf[:m]
	if m < 4 || buf[1] != 0x02 || buf[2] != 0x55 {
		return nil, fmt.Errorf("unexpected HID reply header % x", buf[:min(m, 8)])
	}
	end := min(4+n, m)
	return buf[4:end], nil
}
