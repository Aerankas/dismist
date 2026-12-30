package controller

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/nicko170/dismist/internal/telemetry"
	"github.com/nicko170/dismist/tools/fakeap"
)

// Exact 154-byte ep-req frame captured from mist-ap33-basement (apfw-0.12.27458-lollys-95b8).
const capturedEPReqHex = "0a730a06eaf8bcdee8cc1223d0403c00a8f7d929d193eaf8bcdee8cca8f7d929d19300000504ef00066562656b69651a10249ad130d57c4af89bc9f39b0a6a2aa2220b08b1dbd0d90610bdd9cc412a05089d011028308d01521b617066772d302e31322e32373435382d6c6f6c6c79732d39356238121061702d616374696f6e2d6672616d652d1a1161382d66372d64392d30332d64392d6234"

func mustDecodeHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(strings.ReplaceAll(s, " ", ""))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDecodeCapturedEPReq(t *testing.T) {
	body := mustDecodeHex(t, capturedEPReqHex)
	if len(body) != 154 {
		t.Fatalf("captured frame len = %d, want 154", len(body))
	}
	topic, hashKey, msg, ok := decodeEPRequestEnvelope(body)
	if !ok {
		t.Fatal("decodeEPRequestEnvelope failed")
	}
	if topic != "ap-action-frame-" {
		t.Fatalf("topic = %q, want ap-action-frame-", topic)
	}
	if string(hashKey) != "a8-f7-d9-03-d9-b4" {
		t.Fatalf("hashKey = %q, want a8-f7-d9-03-d9-b4", string(hashKey))
	}
	req, ok := decodeActionFrame(msg)
	if !ok || !req.hasWC || !req.hasWLAN {
		t.Fatalf("decodeActionFrame failed: %+v", req)
	}
	if got := hex.EncodeToString(req.wc[:]); got != "eaf8bcdee8cc" {
		t.Fatalf("wc = %s, want eaf8bcdee8cc", got)
	}
	if got := formatUUID(req.wlan); got != "249ad130-d57c-4af8-9bc9-f39b0a6a2aa2" {
		t.Fatalf("wlan = %s", got)
	}
	if req.channel != 157 {
		t.Fatalf("channel = %d, want 157", req.channel)
	}
	if !isNeighborReportRequest(req.frame) {
		t.Fatalf("expected valid 802.11k Neighbor Report Request frame: %x", req.frame)
	}
	if req.frame[26] != 0xef {
		t.Fatalf("dialogToken = 0x%x, want 0xef", req.frame[26])
	}
}

func TestBuildNeighborReportFrame(t *testing.T) {
	client := [6]byte{0xea, 0xf8, 0xbc, 0xde, 0xe8, 0xcc}
	serving := [6]byte{0xa8, 0xf7, 0xd9, 0x29, 0xd1, 0x93}
	peer5 := [6]byte{0xac, 0x23, 0x16, 0x65, 0x2b, 0x83}
	peer24 := [6]byte{0xac, 0x23, 0x16, 0x65, 0x2b, 0x62}
	peer6 := [6]byte{0xac, 0x23, 0x16, 0x65, 0x2b, 0x99}

	entries := []NeighborReportEntry{
		{BSSID: serving, Band: telemetry.Band5, Channel: 157, PHY: 9, Fast11r: false}, // skipped
		{BSSID: [6]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, Band: telemetry.Band5, Channel: 149, PHY: 9},
		{BSSID: peer5, Band: telemetry.Band5, Channel: 177, PHY: 9, Fast11r: true},
		{BSSID: peer24, Band: telemetry.Band24, Channel: 6, PHY: 9, Fast11r: false},
		{BSSID: peer6, Band: telemetry.Band6, Channel: 37, PHY: 0, Fast11r: false},
	}
	frame := buildNeighborReportFrame(client, serving, 0xef, entries)
	wantLen := 27 + 3*15
	if len(frame) != wantLen {
		t.Fatalf("frame len = %d, want %d", len(frame), wantLen)
	}
	if frame[0] != 0xd0 || frame[24] != 0x05 || frame[25] != 0x05 || frame[26] != 0xef {
		t.Fatalf("unexpected header: %x", frame[:27])
	}
	if !bytes.Equal(frame[4:10], client[:]) || !bytes.Equal(frame[10:16], serving[:]) || !bytes.Equal(frame[16:22], serving[:]) {
		t.Fatalf("unexpected addresses: %x", frame[:24])
	}
	// 2.4 GHz non-11r: Mobility Domain bit (0x0400) must be clear.
	ie1 := frame[27:42]
	info1 := binary.LittleEndian.Uint32(ie1[8:12])
	if ie1[0] != 0x34 || ie1[1] != 13 || !bytes.Equal(ie1[2:8], peer24[:]) || ie1[12] != 81 || ie1[13] != 6 || ie1[14] != 14 {
		t.Fatalf("unexpected 2.4 GHz IE: %x", ie1)
	}
	if info1&0x0400 != 0 {
		t.Fatalf("expected Mobility Domain bit clear on non-11r WLAN, got 0x%x", info1)
	}
	// 5 GHz ch 177 11r: op class 125, Mobility Domain bit set.
	ie2 := frame[42:57]
	info2 := binary.LittleEndian.Uint32(ie2[8:12])
	if ie2[0] != 0x34 || ie2[1] != 13 || !bytes.Equal(ie2[2:8], peer5[:]) || ie2[12] != 125 || ie2[13] != 177 || ie2[14] != 14 {
		t.Fatalf("unexpected 5 GHz IE: %x", ie2)
	}
	if info2&0x0400 == 0 {
		t.Fatalf("expected Mobility Domain bit set on 11r WLAN, got 0x%x", info2)
	}
	// 6 GHz: op class 131, PHY type 14 (HE), HT/VHT clear, HE set.
	ie3 := frame[57:72]
	info3 := binary.LittleEndian.Uint32(ie3[8:12])
	if ie3[12] != 131 || ie3[13] != 37 || ie3[14] != 14 {
		t.Fatalf("unexpected 6 GHz IE: %x", ie3)
	}
	if info3&(0x0800|0x1000) != 0 || info3&0x4000 == 0 {
		t.Fatalf("expected 6 GHz HE only (no HT/VHT), got 0x%x", info3)
	}
}

func TestNeighborReportHeaderValidationAndMalformedPB(t *testing.T) {
	// +HTC frame (Order bit 0x80 set -> 28-byte header).
	htc := make([]byte, 31)
	htc[0] = dot11MgmtAction
	htc[1] = 0x80
	htc[28] = dot11CatRadioMeas
	htc[29] = dot11RMNeighborReq
	htc[30] = 0x42
	if n, ok := neighborReportHeaderLen(htc); !ok || n != 28 {
		t.Fatalf("expected +HTC header len 28, got %d %v", n, ok)
	}
	// Reject ToDS/FromDS.
	htc[1] = 0x01
	if _, ok := neighborReportHeaderLen(htc); ok {
		t.Fatal("expected ToDS frame to be rejected")
	}
	// Reject field 0 in protobuf.
	if walkPB([]byte{0x00, 0x01}, func(_, _ uint64, _ []byte, _ uint64) bool { return true }) {
		t.Fatal("expected field 0 to be rejected")
	}
	// Reject wrong-length duplicate WC field.
	badWC := append(appendPBBytes(nil, 1, make([]byte, 6)), appendPBBytes(nil, 1, make([]byte, 5))...)
	if _, ok := decodeActionFrame(badWC); ok {
		t.Fatal("expected wrong-length duplicate WC to fail")
	}
}

func TestHandleEPReqFeatureFlagAndWireReply(t *testing.T) {
	body := mustDecodeHex(t, capturedEPReqHex)
	peer := [6]byte{0xac, 0x23, 0x16, 0x65, 0x2b, 0x83}

	fixture := newSessionFixture(t, Options{
		ID:     "a8-f7-d9-03-d9-b4",
		Config: []byte(`{"Timestamp":1}`), Revision: 1,
		Neighbors: func(apID, wlanID string) []NeighborReportEntry {
			if apID != "a8-f7-d9-03-d9-b4" || wlanID != "249ad130-d57c-4af8-9bc9-f39b0a6a2aa2" {
				t.Errorf("unexpected lookup args: %s %s", apID, wlanID)
			}
			return []NeighborReportEntry{{BSSID: peer, Band: telemetry.Band5, Channel: 149, PHY: 9}}
		},
	})
	ap := fixture.connect(t, fakeap.DefaultExtras())
	defer ap.Close()

	// Verify feature is off by default and request times out with zero replies.
	if fixture.server.FeatureEnabled(FeatureNeighborReport) {
		t.Fatal("neighbor_report must default off")
	}
	short, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if _, err := ap.Request(short, 2, "ep-req", body); err == nil {
		t.Fatal("ep-req was answered while neighbor_report was off")
	}
	if counters := fixture.server.Counters(); counters.Replies[string(FeatureNeighborReport)] != 0 {
		t.Fatalf("unexpected reply while feature off: %+v", counters.Replies)
	}

	// Enable feature, send frame end-to-end over WebSocket, and decode reply.
	fixture.server.SetFeatures(Features(0).With(FeatureNeighborReport))
	ctx, cancel2 := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel2()
	msg, err := ap.Request(ctx, 2, "ep-req", body)
	if err != nil {
		t.Fatalf("ep-req failed with neighbor_report enabled: %v", err)
	}
	if msg.Subject != "ep-req" || msg.ServiceClass != 2 {
		t.Fatalf("unexpected reply header: %+v", msg)
	}
	var gotWC [6]byte
	var gotFrame []byte
	var gotWLAN [16]byte
	var gotBand uint64
	ok := walkPB(msg.Body, func(field, wire uint64, data []byte, val uint64) bool {
		switch {
		case field == 1 && wire == 2:
			copy(gotWC[:], data)
		case field == 2 && wire == 2:
			gotFrame = data
		case field == 3 && wire == 2:
			copy(gotWLAN[:], data)
		case field == 4 && wire == 0:
			gotBand = val
		}
		return true
	})
	if !ok || hex.EncodeToString(gotWC[:]) != "eaf8bcdee8cc" || gotBand != 1 || len(gotFrame) != 27+15 {
		t.Fatalf("unexpected reply protobuf: ok=%v wc=%x band=%d frame=%x", ok, gotWC, gotBand, gotFrame)
	}
	if formatUUID(gotWLAN) != "249ad130-d57c-4af8-9bc9-f39b0a6a2aa2" {
		t.Fatalf("unexpected reply WLAN: %s", formatUUID(gotWLAN))
	}
	if counters := fixture.server.Counters(); counters.Replies[string(FeatureNeighborReport)] != 1 {
		t.Fatalf("expected 1 neighbor_report reply, got %+v", counters.Replies)
	}
}
