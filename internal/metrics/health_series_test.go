package metrics

import "testing"

func TestLLDPNeighborPortFallback(t *testing.T) {
	store, sessions := fixture(t)
	s := sessions[ap1].(fakeSession)
	detail := fixtureDetail()
	detail.Telemetry.LLDPNeighbors = []LLDPNeighbor{
		{Port: "", ChassisID: "02:aa:00:00:30:01", PortID: "Gi0/7", SystemName: "sw-empty"},
		{Port: "eth1", ChassisID: "02:aa:00:00:30:02", PortID: "Gi0/8", SystemName: "sw-eth1"},
	}
	s.detail = detail
	sessions[ap1] = s
	out := scrape(t, testCollector(store, sessions, Options{Names: true}))
	expectLines(t, out,
		`dismist_ap_lldp_neighbor_info{ap="02-aa-00-00-00-01",chassis_id="02:aa:00:00:30:01",port="eth0",port_id="Gi0/7",site="11111111-1111-4111-8111-111111111111",system_name="sw-empty"} 1`,
		`dismist_ap_lldp_neighbor_info{ap="02-aa-00-00-00-01",chassis_id="02:aa:00:00:30:02",port="eth1",port_id="Gi0/8",site="11111111-1111-4111-8111-111111111111",system_name="sw-eth1"} 1`,
	)
}
