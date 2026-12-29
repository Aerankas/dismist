package compile

import (
	"fmt"
	"strings"
	"testing"

	"github.com/nicko170/dismist/internal/compile/legacyv0"
	"github.com/nicko170/dismist/internal/model"
)

func TestBSSIDIndexLimitByFirmware(t *testing.T) {
	cases := []struct {
		name  string
		fw    string
		index int
		want  bool
	}{
		{"0.12 index 14 allowed", "apfw-0.12.27458-lollys-95b8", 14, true},
		{"0.12 index 15 rejected", "apfw-0.12.27458-lollys-95b8", 15, false},
		{"0.15 index 15 allowed", "apfw-0.15.35064-noro-84df", 15, true},
		{"empty firmware index 15 allowed", "", 15, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			state := newTypedState()
			state.APs[0].Firmware = tc.fw
			state.Networks[0].BSSIDIndex = tc.index
			input, err := InputFor(legacyv0.BundledTemplate(), state, typedAP)
			if err != nil {
				t.Fatal(err)
			}
			_, err = AP(input)
			if tc.want && err != nil {
				t.Fatalf("expected success, got error: %v", err)
			}
			if !tc.want && err == nil {
				t.Fatal("expected error, got nil")
			}
		})
	}
}

func TestSiteMaxAndAssignBSSIDIndex012(t *testing.T) {
	state := newTypedState()
	siteID := state.Sites[0].ID
	state.APs[0].Firmware = "apfw-0.12.27458-lollys-95b8"
	if got := SiteMaxBSSIDIndex(state, siteID); got != 14 {
		t.Fatalf("SiteMaxBSSIDIndex = %d, want 14", got)
	}
	state.Networks = nil
	for i := 1; i <= 14; i++ {
		state.Networks = append(state.Networks, model.Network{
			ID:         fmt.Sprintf("6f2000aa-0000-4000-8000-%012d", i),
			SiteID:     siteID,
			BSSIDIndex: i,
		})
	}
	_, _, err := AssignBSSIDIndex(state, siteID, false)
	if err == nil || !strings.Contains(err.Error(), "1 to 14") {
		t.Fatalf("expected 1..14 exhaustion error, got %v", err)
	}
}
