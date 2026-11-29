// Package drm reads (never writes) the KMS color-management state of the
// CRTC driving a connector: the CTM and GAMMA_LUT blobs. It is used to verify
// what the compositor actually programmed into the hardware.
package drm

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	ioctlGetProperty  = 0xC04064AA // DRM_IOWR(0xAA, struct drm_mode_get_property)
	ioctlGetPropBlob  = 0xC01064AC // DRM_IOWR(0xAC, struct drm_mode_get_blob)
	ioctlObjGetProps  = 0xC02064B9 // DRM_IOWR(0xB9, struct drm_mode_obj_get_properties)
	ioctlSetClientCap = 0x4010640D // DRM_IOW(0x0D, struct drm_set_client_cap)
	clientCapAtomic   = 3          // exposes atomic-only props such as CRTC_ID
	objectConnector   = 0xc0c0c0c0
	objectCRTC        = 0xcccccccc
)

type getProperty struct {
	ValuesPtr      uint64
	EnumBlobPtr    uint64
	PropID         uint32
	Flags          uint32
	Name           [32]byte
	CountValues    uint32
	CountEnumBlobs uint32
}

type getBlob struct {
	BlobID uint32
	Length uint32
	Data   uint64
}

type objGetProps struct {
	PropsPtr      uint64
	PropValuesPtr uint64
	CountProps    uint32
	ObjID         uint32
	ObjType       uint32
	_             uint32
}

func ioctl(fd int, req uintptr, arg unsafe.Pointer) error {
	_, _, e := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), req, uintptr(arg))
	if e != 0 {
		return e
	}
	return nil
}

// props returns name -> value for every property of a KMS object.
func props(fd int, id, typ uint32) (map[string]uint64, error) {
	q := objGetProps{ObjID: id, ObjType: typ}
	if err := ioctl(fd, ioctlObjGetProps, unsafe.Pointer(&q)); err != nil {
		return nil, fmt.Errorf("OBJ_GETPROPERTIES %d: %w", id, err)
	}
	ids := make([]uint32, q.CountProps)
	vals := make([]uint64, q.CountProps)
	if q.CountProps > 0 {
		q.PropsPtr = uint64(uintptr(unsafe.Pointer(&ids[0])))
		q.PropValuesPtr = uint64(uintptr(unsafe.Pointer(&vals[0])))
		if err := ioctl(fd, ioctlObjGetProps, unsafe.Pointer(&q)); err != nil {
			return nil, fmt.Errorf("OBJ_GETPROPERTIES %d: %w", id, err)
		}
	}
	out := map[string]uint64{}
	for i, pid := range ids[:q.CountProps] {
		p := getProperty{PropID: pid}
		if err := ioctl(fd, ioctlGetProperty, unsafe.Pointer(&p)); err != nil {
			return nil, fmt.Errorf("GETPROPERTY %d: %w", pid, err)
		}
		out[string(bytes.TrimRight(p.Name[:], "\x00"))] = vals[i]
	}
	return out, nil
}

func blob(fd int, id uint32) ([]byte, error) {
	if id == 0 {
		return nil, nil
	}
	q := getBlob{BlobID: id}
	if err := ioctl(fd, ioctlGetPropBlob, unsafe.Pointer(&q)); err != nil {
		return nil, fmt.Errorf("GETPROPBLOB %d: %w", id, err)
	}
	buf := make([]byte, q.Length)
	if q.Length > 0 {
		q.Data = uint64(uintptr(unsafe.Pointer(&buf[0])))
		if err := ioctl(fd, ioctlGetPropBlob, unsafe.Pointer(&q)); err != nil {
			return nil, fmt.Errorf("GETPROPBLOB %d: %w", id, err)
		}
	}
	return buf, nil
}

// LUTEntry is one struct drm_color_lut.
type LUTEntry struct{ R, G, B, _ uint16 }

// ColorState is what KMS currently applies on a connector's CRTC.
type ColorState struct {
	CRTC  uint32
	CTM   *[9]float64 // nil = no CTM (identity)
	Gamma []LUTEntry  // nil = no gamma LUT (identity)
}

func fromFixed(v uint64) float64 {
	f := float64(v&^(1<<63)) / (1 << 32)
	if v&(1<<63) != 0 {
		f = -f
	}
	return f
}

// Read returns the color state for a connector such as "DP-1".
func Read(connector string) (ColorState, error) {
	paths, _ := filepath.Glob("/sys/class/drm/card*-" + connector)
	if len(paths) != 1 {
		return ColorState{}, fmt.Errorf("connector %s: found %d sysfs entries", connector, len(paths))
	}
	raw, err := os.ReadFile(filepath.Join(paths[0], "connector_id"))
	if err != nil {
		return ColorState{}, err
	}
	connID, err := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 32)
	if err != nil {
		return ColorState{}, err
	}
	card, _, _ := strings.Cut(filepath.Base(paths[0]), "-")
	fd, err := unix.Open("/dev/dri/"+card, unix.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		return ColorState{}, fmt.Errorf("open /dev/dri/%s: %w", card, err)
	}
	defer unix.Close(fd)
	// Reading state needs no DRM master; the atomic cap only makes the
	// connector's CRTC_ID property visible.
	capArg := [2]uint64{clientCapAtomic, 1}
	if err := ioctl(fd, ioctlSetClientCap, unsafe.Pointer(&capArg)); err != nil {
		return ColorState{}, fmt.Errorf("SET_CLIENT_CAP atomic: %w", err)
	}

	cp, err := props(fd, uint32(connID), objectConnector)
	if err != nil {
		return ColorState{}, err
	}
	st := ColorState{CRTC: uint32(cp["CRTC_ID"])}
	if st.CRTC == 0 {
		return st, fmt.Errorf("connector %s has no CRTC", connector)
	}
	kp, err := props(fd, st.CRTC, objectCRTC)
	if err != nil {
		return st, err
	}
	if b, err := blob(fd, uint32(kp["CTM"])); err != nil {
		return st, err
	} else if len(b) == 72 {
		var m [9]float64
		for i := range m {
			m[i] = fromFixed(binary.LittleEndian.Uint64(b[8*i:]))
		}
		st.CTM = &m
	}
	if b, err := blob(fd, uint32(kp["GAMMA_LUT"])); err != nil {
		return st, err
	} else if len(b) > 0 {
		st.Gamma = make([]LUTEntry, len(b)/8)
		for i := range st.Gamma {
			o := 8 * i
			st.Gamma[i] = LUTEntry{
				R: binary.LittleEndian.Uint16(b[o:]),
				G: binary.LittleEndian.Uint16(b[o+2:]),
				B: binary.LittleEndian.Uint16(b[o+4:]),
			}
		}
	}
	return st, nil
}

// MaxScale summarizes the LUT top entry as a fraction of full scale.
func (s ColorState) MaxScale() (r, g, b float64) {
	if len(s.Gamma) == 0 {
		return 1, 1, 1
	}
	e := s.Gamma[len(s.Gamma)-1]
	return float64(e.R) / math.MaxUint16, float64(e.G) / math.MaxUint16, float64(e.B) / math.MaxUint16
}
