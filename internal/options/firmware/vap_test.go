package firmware

import "testing"

func TestVAPIndexOffsetAndMax(t *testing.T) {
	cases := []struct {
		fw     string
		offset int
		max    int
	}{
		{"apfw-0.12.27458-lollys-95b8", 1, 14},
		{"apfw-0.12.0", 1, 14},
		{"apfw-0.15.35064-noro-84df", 0, 15},
		{"apfw-0.14.12345", 0, 15},
		{"", 0, 15},
	}
	for _, tc := range cases {
		if got := VAPIndexOffset(tc.fw); got != tc.offset {
			t.Errorf("VAPIndexOffset(%q) = %d, want %d", tc.fw, got, tc.offset)
		}
		if got := MaxBSSIDIndex(tc.fw); got != tc.max {
			t.Errorf("MaxBSSIDIndex(%q) = %d, want %d", tc.fw, got, tc.max)
		}
	}
}
