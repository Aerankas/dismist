package controller

// apCmdVerified lists the firmware versions on which the ap-cmd-rx wire
// format (apcmd.go) has been verified on a live AP, with what was
// verified. Add a version only with a recorded run in docs/verification.md
// (design §8.8).
var apCmdVerified = map[string]string{
	"apfw-0.12.27458-lollys-95b8": "AP33-US/AP33-WW: ap-cmd-rx disconnect verified on live APs (see docs/verification.md)",
}

// APCmdVerified reports whether ap-cmd-rx commands have been verified on
// the firmware version.
func APCmdVerified(firmware string) bool {
	_, ok := apCmdVerified[firmware]
	return ok
}
