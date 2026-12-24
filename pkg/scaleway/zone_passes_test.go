package scaleway

import (
	"net/http"
	"testing"

	"github.com/scaleway/scaleway-sdk-go/scw"
)

// fr-par and nl-ams have no cluster: a complete, empty list judges every candidate against an
// empty live set, while a failed list deletes nothing.
func TestZonePassesWithZeroClustersOrAFailedList(t *testing.T) {
	tests := []struct {
		name        string
		clusters    http.HandlerFunc
		wantDeletes int
	}{
		{"complete empty list", liveClusterList(), 4},
		{"failed list", failWith(http.StatusServiceUnavailable, "try later"), 0},
		{"empty first page of two", clusterPages(1, 2), 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := newFakeScaleway(t)
			fake.handle("GET /k8s/v1/regions/fr-par/clusters", tt.clusters)
			fake.handle("GET /instance/v1/zones/fr-par-1/servers", serverList(ticketNode))
			fake.handle("GET /instance/v1/zones/fr-par-1/ips", instanceIPList(ticketIP1))
			fake.handle("GET /vpc-gw/v2/zones/fr-par-1/gateways", gatewayList(t, ticketGateway))
			fake.handle("DELETE /instance/v1/zones/{zone}/servers/{id}", acceptDelete)
			fake.handle("DELETE /instance/v1/zones/{zone}/ips/{id}", acceptDelete)
			fake.handle("DELETE /vpc-gw/v2/zones/{zone}/gateway-networks/{id}", acceptGatewayNetworkDelete)
			fake.handle("DELETE /vpc-gw/v2/zones/{zone}/gateways/{id}", acceptGatewayDelete(t))
			sessions := fake.zoneSessions(scw.ZoneFrPar1)
			options := ScalewayOptions{
				Region: scw.RegionFrPar, Zone: scw.ZoneFrPar1.String(),
				EnableServer: true, EnableInstanceIP: true, EnableGateway: true,
			}

			DeleteStoppedServers(sessions, options)
			DeleteDetachedInstanceIPs(sessions, options)
			DeleteOrphanGateways(sessions, options)

			if got := deletes(fake); len(got) != tt.wantDeletes {
				t.Errorf("deletes = %v, want %d", got, tt.wantDeletes)
			}
		})
	}
}
