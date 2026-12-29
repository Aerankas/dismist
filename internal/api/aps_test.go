package api

import "testing"

func TestIsTestedFirmware(t *testing.T) {
	cases := []struct {
		fw   string
		want bool
	}{
		{TestedFirmware, true},
		{"apfw-0.12.27458-lollys-95b8", true},
		{"apfw-0.12.99999-other", false},
		{"apfw-0.15.00000-other", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := IsTestedFirmware(tc.fw); got != tc.want {
			t.Errorf("IsTestedFirmware(%q) = %v, want %v", tc.fw, got, tc.want)
		}
	}
}
