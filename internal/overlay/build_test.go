package overlay

import "testing"

// Build over a census with a remote FDB entry, an EVPN route and an
// established BGP peer: the fdb VNI must join the VNI view without a type
// assertion panic, the peer must count as established with its prefix count,
// and the VTEP must carry the EVPN route count it served.
func TestBuildFDPeEVPNBGP(t *testing.T) {
	facts := map[string]map[string]any{
		"node-a": {"sections": map[string]any{
			"overlay": map[string]any{"status": "ok", "data": map[string]any{
				"link_type_vxlan":   "3: vxlan0:\n    vxlan id 1010 local 10.0.0.1 dstport 4789 dev eth0\n",
				"bridge_json_fdb":   `[{"dev":"vxlan0","master":"br0","vni":1010,"dst":"00:11:22:33:44:55","remote":true}]`,
				"vtysh_bgp_summary": `{"peers":{"10.0.0.2":{"remoteAs":65001,"pfxRcd":5,"up":"1d3h"}}}`,
				"vtysh_bgp_evpn":    `{"routes":{"rd1":{"2-1010-00:11:22:33:44:55":[{"rd":"65000:1010","rt":"65000:1010","ip":"10.10.10.2","originatingRouter":"10.0.0.2","selected":true}]}}}`,
			}},
		}},
	}
	m := Build(facts, nil, map[string]any{})
	vteps := m["vteps"].([]map[string]any)
	if len(vteps) != 1 {
		t.Fatalf("vteps = %v", vteps)
	}
	if vteps[0]["evpn_routes"] != 1 {
		t.Fatalf("evpn_routes = %v, want 1", vteps[0]["evpn_routes"])
	}
	peers := vteps[0]["bgp_peers"].([]map[string]any)
	if len(peers) != 1 || peers[0]["established"] != true || peers[0]["pfx_rcd"] != 5 {
		t.Fatalf("bgp peer = %v", peers)
	}
	vnis := m["vnis"].([]map[string]any)
	if len(vnis) != 1 || vnis[0]["vni"] != 1010 {
		t.Fatalf("vnis = %v", vnis)
	}
	if got := vnis[0]["routes"]; got != 1 {
		t.Fatalf("routes = %v, want 1", got)
	}
}
