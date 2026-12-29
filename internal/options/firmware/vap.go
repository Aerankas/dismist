package firmware

import "strings"

// MaxBSSIDIndexDefault is the highest BSSID index supported on apfw-0.15
// (and any firmware whose VAP interface index matches BSSIDIndex directly).
const MaxBSSIDIndexDefault = 15

// VAPIndexOffset returns the difference between the reported VAP interface
// index (wlX.N) and BandConfigs[].BSSIDIndex for a firmware build.
// On apfw-0.15, BSSIDIndex N maps to wlX.N (offset 0).
// On apfw-0.12 (e.g. apfw-0.12.27458-lollys-95b8), wlX.1 is reserved and
// BSSIDIndex N maps to wlX.(N+1) (offset 1).
// Other builds (including apfw-0.14.*, not yet verified on live hardware)
// default to offset 0.
func VAPIndexOffset(fw string) int {
	if strings.HasPrefix(fw, "apfw-0.12.") {
		return 1
	}
	return 0
}

// MaxBSSIDIndex returns the highest valid BandConfigs[].BSSIDIndex for a
// firmware build so that the resulting VAP interface index stays within 1..15.
func MaxBSSIDIndex(fw string) int {
	return MaxBSSIDIndexDefault - VAPIndexOffset(fw)
}
