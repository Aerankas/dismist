package controller

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"sort"
	"strings"
	"time"

	"github.com/nicko170/dismist/internal/protocol"
)

const (
	ip6Subject               = "ip6"
	bannedUpdatePort  uint16 = 5829
	minFenceDuration         = 15 * time.Second
	maxFenceDuration         = 120 * time.Second
)

type fenceEntry struct {
	wlanID string
	bssid  string
	until  time.Time
	timer  *time.Timer
}

type bannedUpdateEnvelope struct {
	BannedUpdate bannedUpdateMsg `json:"BannedUpdate"`
}

type bannedUpdateMsg struct {
	Version    int    `json:"Version"`
	WC         string `json:"WC"`
	WLAN       string `json:"WLAN"`
	BSSID      string `json:"BSSID"`
	BannedOrg  bool   `json:"BannedOrg"`
	BannedSite bool   `json:"BannedSite"`
	WLC        string `json:"WLC"`
}

func normaliseFenceMAC(mac string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(mac), ":", "-"))
}

// tunnelPeerIPv6 derives a controller-side source address in the same /64 as
// the AP's registered tun0 IPv6 address.
func tunnelPeerIPv6(dst netip.Addr) netip.Addr {
	b := dst.As16()
	for i := 8; i < 15; i++ {
		b[i] = 0
	}
	b[15] = 1
	peer := netip.AddrFrom16(b)
	if peer == dst {
		b[15] = 2
		peer = netip.AddrFrom16(b)
	}
	return peer
}

// buildIPv6UDPPacket wraps payload in a raw IPv6 + UDP packet with an RFC 8200
// UDP checksum suitable for writing directly to the AP's tun0 via "ip6".
func buildIPv6UDPPacket(srcIP, dstIP netip.Addr, srcPort, dstPort uint16, payload []byte) []byte {
	udpLen := 8 + len(payload)
	pkt := make([]byte, 40+udpLen)

	// IPv6 header
	pkt[0] = 0x60 // version 6
	binary.BigEndian.PutUint16(pkt[4:6], uint16(udpLen))
	pkt[6] = 17 // Next Header: UDP
	pkt[7] = 64 // Hop Limit
	src16 := srcIP.As16()
	dst16 := dstIP.As16()
	copy(pkt[8:24], src16[:])
	copy(pkt[24:40], dst16[:])

	// UDP header
	binary.BigEndian.PutUint16(pkt[40:42], srcPort)
	binary.BigEndian.PutUint16(pkt[42:44], dstPort)
	binary.BigEndian.PutUint16(pkt[44:46], uint16(udpLen))
	copy(pkt[48:], payload)

	// RFC 8200 IPv6 UDP checksum over pseudo-header + UDP header + payload.
	var sum uint32
	for i := 0; i < 16; i += 2 {
		sum += uint32(binary.BigEndian.Uint16(src16[i : i+2]))
		sum += uint32(binary.BigEndian.Uint16(dst16[i : i+2]))
	}
	sum += uint32(udpLen>>16) + uint32(udpLen&0xffff)
	sum += 17 // next header (UDP)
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
	csum := ^uint16(sum)
	if csum == 0 {
		csum = 0xffff
	}
	binary.BigEndian.PutUint16(pkt[46:48], csum)
	return pkt
}

// resolveClientVAPLocked finds the WLAN UUID and BSSID for an associated client.
// Caller must hold s.mu.
func (s *Server) resolveClientVAPLocked(dashedMAC string) (wlanID, bssid string) {
	for k, c := range s.associated {
		if normaliseFenceMAC(k) != dashedMAC && normaliseFenceMAC(c.MAC) != dashedMAC {
			continue
		}
		wlanID = strings.TrimSpace(c.WLANID)
		bssid = normaliseFenceMAC(c.BSSID)
		if wlanID == "" || bssid == "" {
			for _, v := range s.stats.VAPs {
				if bssid != "" && normaliseFenceMAC(v.BSSID) == bssid {
					if wlanID == "" {
						wlanID = strings.TrimSpace(v.WLANID)
					}
					break
				}
			}
		}
		if wlanID == "" || bssid == "" {
			for _, v := range s.stats.VAPs {
				if v.SSID == c.SSID && (c.Band == "" || v.Band == c.Band) {
					if wlanID == "" {
						wlanID = strings.TrimSpace(v.WLANID)
					}
					if bssid == "" {
						bssid = normaliseFenceMAC(v.BSSID)
					}
					break
				}
			}
		}
		return wlanID, bssid
	}
	return "", ""
}

func (s *Server) sendBannedUpdate(conn *apConn, tunnelIP netip.Addr, mac, wlanID, bssid string, banned bool) error {
	payload, err := json.Marshal(bannedUpdateEnvelope{
		BannedUpdate: bannedUpdateMsg{
			Version:    1,
			WC:         mac,
			WLAN:       wlanID,
			BSSID:      bssid,
			BannedOrg:  false,
			BannedSite: banned,
			WLC:        commandSender,
		},
	})
	if err != nil {
		return err
	}
	srcIP := tunnelPeerIPv6(tunnelIP)
	pkt := buildIPv6UDPPacket(srcIP, tunnelIP, bannedUpdatePort, bannedUpdatePort, payload)
	return conn.writeMessage(protocol.Message{Version: 1, ServiceClass: 2, Subject: ip6Subject}, pkt)
}

// FenceClient temporarily bans mac on this AP by sending a native BannedUpdate
// JSON message over the AP's existing "ip6" WSS tunnel (UDP6 port 5829) without
// reconnecting the AP or modifying its config, and guarantees automatic removal
// after duration.
func (s *Server) FenceClient(mac string, duration time.Duration, reason string) error {
	dashed := normaliseFenceMAC(mac)
	if dashed == "" {
		return ErrInvalidCommand
	}
	if duration < minFenceDuration {
		duration = minFenceDuration
	}
	if duration > maxFenceDuration {
		duration = maxFenceDuration
	}

	s.mu.Lock()
	conn := s.active
	if conn == nil {
		s.mu.Unlock()
		return ErrNotConnected
	}
	tunnelIP, err := netip.ParseAddr(strings.TrimSpace(s.status.TunnelIPv6))
	if err != nil || !tunnelIP.IsValid() || !tunnelIP.Is6() {
		s.mu.Unlock()
		return errors.New("AP tunnel IPv6 address not registered")
	}
	wlanID, bssid := s.resolveClientVAPLocked(dashed)
	if wlanID == "" {
		s.mu.Unlock()
		return errors.New("client WLAN not found on AP")
	}
	s.mu.Unlock()

	if err := s.sendBannedUpdate(conn, tunnelIP, dashed, wlanID, bssid, true); err != nil {
		return err
	}

	now := time.Now()
	s.mu.Lock()
	if s.fencedMACs == nil {
		s.fencedMACs = make(map[string]fenceEntry)
	}
	if old, ok := s.fencedMACs[dashed]; ok && old.timer != nil {
		old.timer.Stop()
	}
	timer := time.AfterFunc(duration, func() { s.UnfenceClient(dashed) })
	s.fencedMACs[dashed] = fenceEntry{
		wlanID: wlanID,
		bssid:  bssid,
		until:  now.Add(duration),
		timer:  timer,
	}
	s.emitLocked(Event{
		At:        now,
		Kind:      EventAction,
		Severity:  SeverityInfo,
		Title:     "Soft-fenced client on AP",
		Detail:    fmt.Sprintf("%s for %ds (%s)", dashed, int(duration.Seconds()), commandReason(reason)),
		ClientMAC: dashed,
	})
	s.mu.Unlock()
	s.flush()
	return nil
}

// UnfenceClient clears a client's temporary soft fence on this AP by sending a
// BannedUpdate with BannedSite=false over the "ip6" WSS tunnel. Returns true if
// mac was fenced.
func (s *Server) UnfenceClient(mac string) bool {
	dashed := normaliseFenceMAC(mac)
	if dashed == "" {
		return false
	}

	s.mu.Lock()
	entry, ok := s.fencedMACs[dashed]
	if !ok {
		s.mu.Unlock()
		return false
	}
	if entry.timer != nil {
		entry.timer.Stop()
	}
	delete(s.fencedMACs, dashed)
	conn := s.active
	tunnelStr := strings.TrimSpace(s.status.TunnelIPv6)
	s.mu.Unlock()

	if conn != nil && entry.wlanID != "" {
		if tunnelIP, err := netip.ParseAddr(tunnelStr); err == nil && tunnelIP.IsValid() && tunnelIP.Is6() {
			if err := s.sendBannedUpdate(conn, tunnelIP, dashed, entry.wlanID, entry.bssid, false); err == nil {
				s.mu.Lock()
				s.emitLocked(Event{
					At:        time.Now(),
					Kind:      EventAction,
					Severity:  SeverityInfo,
					Title:     "Cleared soft fence on AP",
					Detail:    dashed,
					ClientMAC: dashed,
				})
				s.mu.Unlock()
				s.flush()
			}
		}
	}
	return true
}

// FencedClients returns sorted active fenced MAC addresses, pruning expired entries.
func (s *Server) FencedClients() []string {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.fencedMACs))
	for mac, entry := range s.fencedMACs {
		if now.After(entry.until) {
			if entry.timer != nil {
				entry.timer.Stop()
			}
			delete(s.fencedMACs, mac)
			continue
		}
		out = append(out, mac)
	}
	sort.Strings(out)
	return out
}
