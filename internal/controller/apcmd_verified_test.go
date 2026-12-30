package controller

import "testing"

func TestAPCmdVerified(t *testing.T) {
	if !APCmdVerified("apfw-0.12.27458-lollys-95b8") {
		t.Fatal("expected apfw-0.12.27458-lollys-95b8 to be marked ap-cmd-rx verified")
	}
	if APCmdVerified("apfw-0.12.00000-unknown") {
		t.Fatal("expected unknown firmware not to be marked ap-cmd-rx verified")
	}
}
