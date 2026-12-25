package main

import (
	"errors"
	"fmt"

	"github.com/TimRots/lg-dualup-dim/internal/drm"
	"github.com/TimRots/lg-dualup-dim/internal/mutter"
)

func mutterTarget() (*mutter.Client, mutter.Target, error) {
	m, err := findMonitor()
	if err != nil {
		return nil, mutter.Target{}, err
	}
	c, err := mutter.Connect()
	if err != nil {
		return nil, mutter.Target{}, err
	}
	t, err := c.Find(m.Connector)
	if err != nil {
		c.Close()
		return nil, mutter.Target{}, err
	}
	return c, t, nil
}

func cmdGamma(args []string) error {
	if len(args) != 0 {
		return errors.New("gamma takes no arguments; use \"soft\" to change the LUT")
	}
	c, t, err := mutterTarget()
	if err != nil {
		return err
	}
	defer c.Close()
	r, g, b, err := c.Gamma(t)
	if err != nil {
		return err
	}
	n := len(r)
	fmt.Printf("mutter crtc %d, LUT size %d\n", t.CRTC, n)
	for _, i := range []int{0, n / 4, n / 2, 3 * n / 4, n - 1} {
		fmt.Printf("  [%4d] r=%5d g=%5d b=%5d\n", i, r[i], g[i], b[i])
	}
	return nil
}

func cmdStatus() error {
	m, err := findMonitor()
	if err != nil {
		return err
	}
	st, err := drm.Read(m.Connector)
	if err != nil {
		return err
	}
	fmt.Printf("%s on KMS crtc %d\n", m.Connector, st.CRTC)
	if st.CTM == nil {
		fmt.Println("CTM        none (identity)")
	} else {
		c := st.CTM
		fmt.Printf("CTM        [%.4f %.4f %.4f | %.4f %.4f %.4f | %.4f %.4f %.4f]\n", c[0], c[1], c[2], c[3], c[4], c[5], c[6], c[7], c[8])
	}
	if st.Gamma == nil {
		fmt.Println("GAMMA_LUT  none (identity)")
	} else {
		r, g, b := st.MaxScale()
		fmt.Printf("GAMMA_LUT  %d entries, top entry r=%.3f g=%.3f b=%.3f\n", len(st.Gamma), r, g, b)
	}
	return nil
}
