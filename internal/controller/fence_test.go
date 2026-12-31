package controller

import (
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/nicko170/dismist/internal/auth"
	"github.com/nicko170/dismist/internal/protocol"
	"github.com/nicko170/dismist/internal/telemetry"
)

func verifyIPv6UDPChecksum(t *testing.T, pkt []byte) {
	t.Helper()
	if len(pkt) < 48 {
		t.Fatalf("packet too short: %d", len(pkt))
	}
	udpLen := int(binary.BigEndian.Uint16(pkt[44:46]))
	var sum uint32
	for i := 8; i < 40; i += 2 {
		sum += uint32(binary.BigEndian.Uint16(pkt[i : i+2]))
	}
	sum += uint32(udpLen>>16) + uint32(udpLen&0xffff)
	sum += 17 // Next Header: UDP
	for i := 40; i < len(pkt); i += 2 {
		if i+1 < len(pkt) {
			sum += uint32(binary.BigEndian.Uint16(pkt[i : i+2]))
		} else {
			sum += uint32(pkt[i]) << 8
		}
	}
	for (sum >> 16) != 0 {
		sum = (sum & 0xffff) + (sum >> 16)
	}
	if uint16(sum) != 0xffff {
		t.Fatalf("invalid IPv6 UDP checksum fold: got 0x%04x, want 0xffff", uint16(sum))
	}
}

func TestBuildIPv6UDPPacket(t *testing.T) {
	dst := netip.MustParseAddr("fd28:49be:757:7663:0:a8f7:d903:d9b4")
	src := tunnelPeerIPv6(dst)
	if src != netip.MustParseAddr("fd28:49be:757:7663::1") {
		t.Fatalf("unexpected peer IPv6: %s", src)
	}
	// Collision fallback when dst is already ::1.
	dstOne := netip.MustParseAddr("fd28:49be:757:7663::1")
	if got := tunnelPeerIPv6(dstOne); got != netip.MustParseAddr("fd28:49be:757:7663::2") {
		t.Fatalf("expected ::2 collision fallback, got %s", got)
	}

	for _, payload := range [][]byte{[]byte(`{"ok":true}`), []byte(`{"odd":12}`)} {
		pkt := buildIPv6UDPPacket(src, dst, bannedUpdatePort, bannedUpdatePort, payload)
		if pkt[0]>>4 != 6 {
			t.Fatalf("version: got %d, want 6", pkt[0]>>4)
		}
		wantLen := uint16(8 + len(payload))
		if got := binary.BigEndian.Uint16(pkt[4:6]); got != wantLen {
			t.Fatalf("IPv6 payload length: got %d, want %d", got, wantLen)
		}
		if pkt[6] != 17 {
			t.Fatalf("next header: got %d, want 17", pkt[6])
		}
		if pkt[7] != 64 {
			t.Fatalf("hop limit: got %d, want 64", pkt[7])
		}
		if got := binary.BigEndian.Uint16(pkt[40:42]); got != bannedUpdatePort {
			t.Fatalf("src port: got %d, want %d", got, bannedUpdatePort)
		}
		if got := binary.BigEndian.Uint16(pkt[42:44]); got != bannedUpdatePort {
			t.Fatalf("dst port: got %d, want %d", got, bannedUpdatePort)
		}
		if got := binary.BigEndian.Uint16(pkt[44:46]); got != wantLen {
			t.Fatalf("UDP length: got %d, want %d", got, wantLen)
		}
		if got := string(pkt[48:]); got != string(payload) {
			t.Fatalf("payload mismatch: got %q, want %q", got, string(payload))
		}
		verifyIPv6UDPChecksum(t, pkt)
	}
}

func TestSoftFenceBannedUpdateAndExpiry(t *testing.T) {
	a, hello, _, _ := testAuthFixture()
	config := []byte(`{"ID":"ap-1","Timestamp":123,"WLANs":[]}`)
	rec := &recorder{}
	var handler *Server
	tlsServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(w, r)
	}))
	defer tlsServer.Close()

	var err error
	handler, err = NewServer(rec.options(Options{
		ID: "ap-1", Secret: a.Secret,
		CertDER: tlsServer.Certificate().Raw, Config: config,
		ServerName: "example-controller", Revision: 3,
		Timings: fastTimings(),
	}))
	if err != nil {
		t.Fatal(err)
	}

	dialer := websocket.Dialer{
		Subprotocols:    []string{"mist-ep-v0"},
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}
	conn, _, err := dialer.Dial("wss"+strings.TrimPrefix(tlsServer.URL, "https")+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	write := func(serviceClass byte, subject string, handle uint64, body any) {
		t.Helper()
		var data []byte
		if raw, ok := body.([]byte); ok {
			data = raw
		} else {
			data, err = json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
		}
		frame, err := protocol.Encode(protocol.Message{Version: 1, ServiceClass: serviceClass, Subject: subject, Handle: handle, Body: data})
		if err != nil {
			t.Fatal(err)
		}
		if err := conn.WriteMessage(websocket.BinaryMessage, frame); err != nil {
			t.Fatal(err)
		}
	}
	readMsg := func() protocol.Message {
		t.Helper()
		_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		_, raw, err := conn.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		msg, err := protocol.Decode(raw)
		if err != nil {
			t.Fatal(err)
		}
		return msg
	}

	// Authenticate fake AP over WSS.
	write(2, "ep-auth", 42, hello)
	var reply1 Reply1
	if err := json.Unmarshal(readMsg().Body, &reply1); err != nil {
		t.Fatal(err)
	}
	cert := tlsServer.Certificate().Raw
	cipherSuite := conn.UnderlyingConn().(*tls.Conn).ConnectionState().CipherSuite
	context := auth.Version2Context(auth.ContextInputs{
		Version: 2, ID: hello.ID, Model: hello.Model, Firmware: hello.Firmware,
		Suite: 1, Cert: cert, CipherSuite: cipherSuite, Entity: "CLIENT",
	})
	var qcArray, qsArray [32]byte
	copy(qcArray[:], hello.QC)
	copy(qsArray[:], reply1.QS)
	rc := auth.ServerProof(auth.Inputs{
		Secret: a.Secret, Counter: hello.Counter, QC: qsArray, QS: qcArray,
		Context: context, DateTimeNS: reply1.DateTimeNS,
	})
	write(2, "ep-auth", 42, Reply2{
		Version: 2, NextDateTimeNS: reply1.DateTimeNS + 1, Authed: true, RC: rc[:],
	})
	var reply3 Reply3
	if err := json.Unmarshal(readMsg().Body, &reply3); err != nil || !reply3.Authed {
		t.Fatalf("auth failed: %+v err=%v", reply3, err)
	}
	waitStatus(t, handler, func(s Status) bool { return s.Connected })

	// Error path 1: missing TunnelIPv6.
	if err := handler.FenceClient("c4:4f:33:e4:92:f1", 15*time.Second, "SIGNAL_WIN"); err == nil {
		t.Fatal("expected error when TunnelIPv6 is not registered")
	}

	// Register AP tunnel IPv6 via ep-ip-register.
	tunnelIP := netip.MustParseAddr("fd28:49be:757:7663:0:a8f7:d903:d9b4")
	rawIP := tunnelIP.As16()
	write(2, "ep-ip-register", 43, rawIP[:])
	waitStatus(t, handler, func(s Status) bool { return s.TunnelIPv6 == tunnelIP.String() })

	// Error path 2: unknown client.
	if err := handler.FenceClient("c4:4f:33:e4:92:f1", 15*time.Second, "SIGNAL_WIN"); err == nil {
		t.Fatal("expected error when client is not associated")
	}

	// Populate associated client and VAPs (using colon MAC to test normalization).
	handler.mu.Lock()
	handler.stats.VAPs = []telemetry.VAP{{
		WLANID: "1b5f7d5d-6476-4479-ba61-986121a9d294",
		BSSID:  "A8:F7:D9:29:D1:75",
		SSID:   "ebekiot",
		Band:   "2.4",
	}}
	handler.associated["c4:4f:33:e4:92:f1"] = telemetry.Client{
		MAC:   "c4:4f:33:e4:92:f1",
		SSID:  "ebekiot",
		Band:  "2.4",
		BSSID: "a8:f7:d9:29:d1:75",
	}
	handler.mu.Unlock()

	// Fence client: verify ip6 frame carrying valid IPv6+UDP+BannedUpdate(BannedSite=true).
	if err := handler.FenceClient("c4:4f:33:e4:92:f1", 15*time.Second, "SIGNAL_WIN"); err != nil {
		t.Fatalf("FenceClient: %v", err)
	}
	banMsg := readMsg()
	if banMsg.Subject != ip6Subject || banMsg.Handle != 0 || banMsg.ServiceClass != 2 {
		t.Fatalf("unexpected fence frame header: subject=%q handle=%d class=%d", banMsg.Subject, banMsg.Handle, banMsg.ServiceClass)
	}
	verifyIPv6UDPChecksum(t, banMsg.Body)
	gotDst, _ := netip.AddrFromSlice(banMsg.Body[24:40])
	if gotDst != tunnelIP {
		t.Fatalf("dst IP: got %s, want %s", gotDst, tunnelIP)
	}
	if port := binary.BigEndian.Uint16(banMsg.Body[42:44]); port != bannedUpdatePort {
		t.Fatalf("dst port: got %d, want %d", port, bannedUpdatePort)
	}
	var env bannedUpdateEnvelope
	if err := json.Unmarshal(banMsg.Body[48:], &env); err != nil {
		t.Fatalf("unmarshal BannedUpdate: %v", err)
	}
	bu := env.BannedUpdate
	if bu.Version != 1 || bu.WC != "c4-4f-33-e4-92-f1" || bu.WLAN != "1b5f7d5d-6476-4479-ba61-986121a9d294" ||
		bu.BSSID != "a8-f7-d9-29-d1-75" || !bu.BannedSite || bu.BannedOrg {
		t.Fatalf("unexpected BannedUpdate payload: %+v", bu)
	}
	if got := handler.FencedClients(); len(got) != 1 || got[0] != "c4-4f-33-e4-92-f1" {
		t.Fatalf("unexpected FencedClients: %+v", got)
	}

	// Unfence client: verify ip6 frame carrying BannedSite=false and connection stays open.
	if !handler.UnfenceClient("c4:4f:33:e4:92:f1") {
		t.Fatal("expected UnfenceClient to return true")
	}
	unbanMsg := readMsg()
	if unbanMsg.Subject != ip6Subject || unbanMsg.Handle != 0 || unbanMsg.ServiceClass != 2 {
		t.Fatalf("unexpected unfence frame header: subject=%q handle=%d class=%d", unbanMsg.Subject, unbanMsg.Handle, unbanMsg.ServiceClass)
	}
	verifyIPv6UDPChecksum(t, unbanMsg.Body)
	if err := json.Unmarshal(unbanMsg.Body[48:], &env); err != nil {
		t.Fatalf("unmarshal unban BannedUpdate: %v", err)
	}
	bu = env.BannedUpdate
	if bu.Version != 1 || bu.WC != "c4-4f-33-e4-92-f1" || bu.WLAN != "1b5f7d5d-6476-4479-ba61-986121a9d294" ||
		bu.BSSID != "a8-f7-d9-29-d1-75" || bu.BannedSite || bu.BannedOrg {
		t.Fatalf("unexpected unban payload: %+v", bu)
	}
	if got := handler.FencedClients(); len(got) != 0 {
		t.Fatalf("expected empty FencedClients after unfence, got %+v", got)
	}
	if !handler.Status().Connected {
		t.Fatal("expected AP connection to stay open after fence/unfence")
	}
}
