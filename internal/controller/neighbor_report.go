package controller

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/nicko170/dismist/internal/protocol"
	"github.com/nicko170/dismist/internal/telemetry"
)

const (
	actionFrameTopic        = "ap-action-frame-"
	dot11MgmtAction         = 0xd0
	dot11CatRadioMeas       = 0x05
	dot11RMNeighborReq      = 0x04
	dot11RMNeighborResp     = 0x05
	dot11IENeighborRep      = 0x34
	maxNeighborReportIEs    = 16
	maxActionFrameOpaqueLen = 256
	neighborReplyMinGap     = 50 * time.Millisecond
)

// NeighborReportEntry describes one live VAP candidate for an IEEE 802.11k
// Neighbor Report Response.
type NeighborReportEntry struct {
	BSSID   [6]byte
	Band    string // telemetry.Band24, Band5, or Band6
	Channel int
	PHY     int  // telemetry radio PHY (9 = 802.11ax/HE)
	Fast11r bool // true when the WLAN has 802.11r FT enabled
}

type actionFrameReq struct {
	wc      [6]byte
	hasWC   bool
	frame   []byte
	wlan    [16]byte
	hasWLAN bool
	channel int
	opaque  []byte
}

// NeighborVAPs returns whether the AP is connected along with shallow copies
// of its access radios and live VAPs, avoiding full TelemetrySnapshot cloning
// and client sorting on the ep-req hot path.
func (s *Server) NeighborVAPs() (connected bool, radios []telemetry.RadioStats, vaps []telemetry.VAP) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.status.Connected {
		return false, nil, nil
	}
	radios = append([]telemetry.RadioStats(nil), s.stats.Radios...)
	vaps = append([]telemetry.VAP(nil), s.stats.VAPs...)
	return true, radios, vaps
}

// handleEPReq answers ep-req frames (topic "ap-action-frame-") containing
// IEEE 802.11k Neighbor Report Requests when FeatureNeighborReport is on.
// Otherwise it returns silently (counted under frameSubjects "ep-req").
func (s *Server) handleEPReq(conn *apConn, message protocol.Message) error {
	if message.ServiceClass != 2 || !s.FeatureEnabled(FeatureNeighborReport) || s.neighbors == nil {
		return nil
	}
	topic, hashKey, msg, ok := decodeEPRequestEnvelope(message.Body)
	if !ok || topic != actionFrameTopic {
		return nil
	}
	// Never trust hashKey for tenant/site lookup; reject explicit mismatches.
	if len(hashKey) > 0 && string(hashKey) != s.auth.ID {
		return nil
	}
	req, ok := decodeActionFrame(msg)
	if !ok || !req.hasWC || !req.hasWLAN || !isUnicastMAC(req.wc) || len(req.opaque) > maxActionFrameOpaqueLen {
		return nil
	}
	hdrLen, ok := neighborReportHeaderLen(req.frame)
	if !ok {
		return nil
	}
	// Lightweight per-AP rate limit to prevent RF action-frame floods from
	// amplifying into repeated controller lookups.
	now := time.Now()
	s.mu.Lock()
	if !s.lastNeighborReply.IsZero() && now.Sub(s.lastNeighborReply) < neighborReplyMinGap {
		s.mu.Unlock()
		return nil
	}
	s.lastNeighborReply = now
	s.mu.Unlock()

	var serving [6]byte
	copy(serving[:], req.frame[16:22])
	if !isUnicastMAC(serving) {
		copy(serving[:], req.frame[4:10])
	}
	if !isUnicastMAC(serving) {
		return nil
	}
	dialogToken := req.frame[hdrLen+2]
	wlanID := formatUUID(req.wlan)
	// Call s.neighbors without holding s.mu so the registry can safely read
	// peer AP snapshots without any lock-order cycle.
	entries := s.neighbors(s.auth.ID, wlanID)
	respFrame := buildNeighborReportFrame(req.wc, serving, dialogToken, entries)
	band := wifiBandForServing(serving, entries, req.channel)
	replyBody := encodeActionFrameReply(req.wc, respFrame, req.wlan, band, req.opaque)
	if err := conn.reply(message, replyBody); err != nil {
		return err
	}
	s.counters.reply(FeatureNeighborReport)
	return nil
}

func isUnicastMAC(mac [6]byte) bool {
	return mac != ([6]byte{}) && (mac[0]&1) == 0
}

// neighborReportHeaderLen validates an IEEE 802.11k Neighbor Report Request
// management action frame and returns its MAC header length (24, or 28 when
// +HTC / Order bit is set).
func neighborReportHeaderLen(frame []byte) (int, bool) {
	if len(frame) < 27 {
		return 0, false
	}
	if frame[0] != dot11MgmtAction || (frame[1]&0x03) != 0 {
		return 0, false
	}
	hdrLen := 24
	if (frame[1] & 0x80) != 0 {
		hdrLen = 28
	}
	if len(frame) < hdrLen+3 {
		return 0, false
	}
	if frame[hdrLen] != dot11CatRadioMeas || frame[hdrLen+1] != dot11RMNeighborReq {
		return 0, false
	}
	return hdrLen, true
}

func isNeighborReportRequest(frame []byte) bool {
	_, ok := neighborReportHeaderLen(frame)
	return ok
}

// buildNeighborReportFrame builds an IEEE 802.11k Neighbor Report Response
// management action frame (24-byte MAC header + Category 5 + Action 5 +
// Dialog Token + Neighbor Report IEs).
func buildNeighborReportFrame(client, serving [6]byte, dialogToken byte, entries []NeighborReportEntry) []byte {
	frame := make([]byte, 0, 27+len(entries)*15)
	frame = append(frame, dot11MgmtAction, 0x00, 0x00, 0x00)
	frame = append(frame, client[:]...)
	frame = append(frame, serving[:]...)
	frame = append(frame, serving[:]...)
	frame = append(frame, 0x00, 0x00) // Sequence Control
	frame = append(frame, dot11CatRadioMeas, dot11RMNeighborResp, dialogToken)

	sorted := append([]NeighborReportEntry(nil), entries...)
	sort.Slice(sorted, func(i, j int) bool {
		return bytes.Compare(sorted[i].BSSID[:], sorted[j].BSSID[:]) < 0
	})
	seen := map[[6]byte]bool{serving: true}
	count := 0
	for _, entry := range sorted {
		if count >= maxNeighborReportIEs || !isUnicastMAC(entry.BSSID) || seen[entry.BSSID] {
			continue
		}
		opClass := operatingClass(entry.Band, entry.Channel)
		if opClass == 0 || entry.Channel < 1 || entry.Channel > 255 {
			continue
		}
		seen[entry.BSSID] = true
		info := bssidInfo(entry.Band, entry.PHY, entry.Fast11r)
		phyType := dot11kPHYType(entry.Band, entry.PHY)
		frame = append(frame, dot11IENeighborRep, 13)
		frame = append(frame, entry.BSSID[:]...)
		frame = binary.LittleEndian.AppendUint32(frame, info)
		frame = append(frame, opClass, byte(entry.Channel), phyType)
		count++
	}
	return frame
}

func operatingClass(band string, channel int) byte {
	switch band {
	case telemetry.Band24:
		if channel >= 1 && channel <= 13 {
			return 81
		}
		if channel == 14 {
			return 82
		}
	case telemetry.Band5:
		switch {
		case channel >= 36 && channel <= 48:
			return 115
		case channel >= 52 && channel <= 64:
			return 118
		case channel >= 100 && channel <= 144:
			return 121
		case channel >= 149 && channel <= 161:
			return 124
		case channel >= 165 && channel <= 177:
			return 125
		}
	case telemetry.Band6:
		if channel >= 1 && channel <= 233 {
			return 131
		}
	}
	return 0
}

func dot11kPHYType(band string, phy int) byte {
	if band == telemetry.Band6 || phy == 9 {
		return 14 // HE (802.11ax)
	}
	if band == telemetry.Band5 {
		return 9 // VHT (802.11ac)
	}
	return 7 // HT (802.11n)
}

func bssidInfo(band string, phy int, fast11r bool) uint32 {
	// AP Reachability=3 (reachable), Security=1 (same security domain),
	// Key Scope=0.
	info := uint32(0x03 | 0x04)
	if band == telemetry.Band5 || band == telemetry.Band6 {
		// Spectrum Mgmt + QoS + APSD + Radio Meas (bits 4..7).
		info |= 0x00f0
	} else {
		// QoS + APSD + Radio Meas (bits 5..7).
		info |= 0x00e0
	}
	if fast11r {
		// Mobility Domain (bit 10).
		info |= 0x0400
	}
	if band == telemetry.Band6 {
		// 6 GHz supports HE only (no HT/VHT).
		info |= 0x4000
		return info
	}
	// HT (bit 11).
	info |= 0x0800
	if band == telemetry.Band5 {
		// VHT (bit 12).
		info |= 0x1000
	}
	if phy == 9 {
		// HE (bit 14).
		info |= 0x4000
	}
	return info
}

func wifiBandForServing(serving [6]byte, entries []NeighborReportEntry, channel int) uint64 {
	for _, entry := range entries {
		if entry.BSSID == serving {
			switch entry.Band {
			case telemetry.Band24:
				return 0
			case telemetry.Band5:
				return 1
			case telemetry.Band6:
				return 2
			}
		}
	}
	return wifiBandFromChannel(channel)
}

func wifiBandFromChannel(channel int) uint64 {
	if channel >= 1 && channel <= 14 {
		return 0 // 2.4 GHz
	}
	if channel >= 32 && channel <= 177 {
		return 1 // 5 GHz
	}
	return 0
}

func formatUUID(id [16]byte) string {
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		id[0:4], id[4:6], id[6:8], id[8:10], id[10:16])
}

// decodeEPRequestEnvelope decodes msgs.EPRequestEnvelope:
// 1: Msg ([]byte), 2: Topic (string), 3: HashKey ([]byte).
func decodeEPRequestEnvelope(body []byte) (topic string, hashKey, msg []byte, ok bool) {
	err := walkPB(body, func(field uint64, wire uint64, data []byte, _ uint64) bool {
		if wire != 2 {
			return true
		}
		switch field {
		case 1:
			msg = data
		case 2:
			topic = string(data)
		case 3:
			hashKey = data
		}
		return true
	})
	return topic, hashKey, msg, err && len(msg) > 0 && topic != ""
}

// decodeActionFrame decodes msgs.ActionFrame:
// 1: WC (6 bytes), 2: Frame ([]byte), 3: WLAN (16-byte UUID),
// 5: Channel ({1: channel}), 11: Opaque ([]byte).
func decodeActionFrame(body []byte) (actionFrameReq, bool) {
	var req actionFrameReq
	ok := walkPB(body, func(field uint64, wire uint64, data []byte, _ uint64) bool {
		if wire != 2 {
			return true
		}
		switch field {
		case 1:
			if len(data) != 6 {
				return false
			}
			copy(req.wc[:], data)
			req.hasWC = true
		case 2:
			req.frame = data
		case 3:
			if len(data) != 16 {
				return false
			}
			copy(req.wlan[:], data)
			req.hasWLAN = true
		case 5:
			return walkPB(data, func(cf uint64, cw uint64, _ []byte, val uint64) bool {
				if cf == 1 && cw == 0 {
					req.channel = int(val)
				}
				return true
			})
		case 11:
			req.opaque = data
		}
		return true
	})
	return req, ok
}

// encodeActionFrameReply encodes msgs.ActionFrameReply:
// 1: WC (6 bytes), 2: Frame ([]byte), 3: WLAN (16 bytes),
// 4: Band (varint), 11: Opaque ([]byte).
func encodeActionFrameReply(wc [6]byte, frame []byte, wlan [16]byte, band uint64, opaque []byte) []byte {
	var out []byte
	out = appendPBBytes(out, 1, wc[:])
	out = appendPBBytes(out, 2, frame)
	out = appendPBBytes(out, 3, wlan[:])
	if band > 0 {
		out = binary.AppendUvarint(out, 4<<3)
		out = binary.AppendUvarint(out, band)
	}
	if len(opaque) > 0 {
		out = appendPBBytes(out, 11, opaque)
	}
	return out
}

func appendPBBytes(dst []byte, field uint64, val []byte) []byte {
	dst = binary.AppendUvarint(dst, (field<<3)|2)
	dst = binary.AppendUvarint(dst, uint64(len(val)))
	return append(dst, val...)
}

func walkPB(body []byte, fn func(field, wire uint64, data []byte, varint uint64) bool) bool {
	for len(body) > 0 {
		key, n := binary.Uvarint(body)
		if n <= 0 || key > math.MaxUint32 {
			return false
		}
		body = body[n:]
		field, wire := key>>3, key&7
		if field == 0 {
			return false
		}
		switch wire {
		case 0:
			val, n := binary.Uvarint(body)
			if n <= 0 {
				return false
			}
			body = body[n:]
			if !fn(field, wire, nil, val) {
				return false
			}
		case 1:
			if len(body) < 8 {
				return false
			}
			body = body[8:]
		case 2:
			ln, n := binary.Uvarint(body)
			if n <= 0 || ln > uint64(len(body)-n) {
				return false
			}
			data := body[n : n+int(ln)]
			body = body[n+int(ln):]
			if !fn(field, wire, data, 0) {
				return false
			}
		case 5:
			if len(body) < 4 {
				return false
			}
			body = body[4:]
		default:
			return false
		}
	}
	return true
}
