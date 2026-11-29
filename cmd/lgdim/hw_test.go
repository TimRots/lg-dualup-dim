package main

import "testing"

func TestScaleGains(t *testing.T) {
	if got := scaleGains([3]uint16{50, 50, 50}, 30); got != [3]uint16{15, 15, 15} {
		t.Errorf("30%% = %v", got)
	}
	// Never 0: gain 0 may blank the panel.
	if got := scaleGains([3]uint16{50, 48, 10}, 4); got != [3]uint16{2, 2, 1} {
		t.Errorf("4%% = %v", got)
	}
}

func TestAdjustStepsDarkenMonotonically(t *testing.T) {
	s := adjustSteps()
	for i := 1; i < len(s); i++ {
		a, b := s[i-1], s[i]
		darker := b.Backlight < a.Backlight || (b.Backlight == a.Backlight && b.GainPercent < a.GainPercent)
		if !darker {
			t.Fatalf("step %d (%v) is not darker than step %d (%v)", i, b, i-1, a)
		}
	}
	if last := s[len(s)-1]; last.GainPercent < minGainPercent {
		t.Errorf("last step %v below the gain floor", last)
	}
	if i := nearestStep(s, hwLevel{Backlight: 0, GainPercent: 30}); s[i].GainPercent != 30 {
		t.Errorf("nearest to 30%% = %v", s[i])
	}
}

func TestLevelMapping(t *testing.T) {
	cases := []struct {
		level float64
		want  hwLevel
	}{
		{100, hwLevel{Backlight: 100, GainPercent: 100}},
		{65, hwLevel{Backlight: 30, GainPercent: 100}},
		{50, hwLevel{Backlight: 0, GainPercent: 100}},
		{0, hwLevel{Backlight: 0, GainPercent: minGainPercent}},
	}
	for _, c := range cases {
		if got := levelToHW(c.level); got != c.want {
			t.Errorf("levelToHW(%v) = %+v, want %+v", c.level, got, c.want)
		}
	}
	for l := 0.0; l <= 100; l += 0.5 {
		h := levelToHW(l)
		if h.Backlight > 100 || h.GainPercent < minGainPercent || h.GainPercent > 100 {
			t.Fatalf("levelToHW(%v) out of range: %+v", l, h)
		}
		// Round trip, except that the backlight is rounded to an integer.
		if back := hwToLevel(h); back < l-0.26 || back > l+0.26 {
			t.Fatalf("level %v -> %+v -> %v", l, h, back)
		}
	}
}

func TestDefaultModesInRange(t *testing.T) {
	for _, m := range defaultModes {
		if m.Level < 0 || m.Level > 100 || m.Name == "" {
			t.Errorf("bad default mode %+v", m)
		}
	}
}
