package scaleway

import (
	"github.com/scaleway/scaleway-sdk-go/scw"
)

// Fixtures shaped like the ticket's leftovers (cluster z7fce20ca, gone) and like the live test
// cluster qovery-scaleway-tests-waw (z98aedc53). Every UUID is made up.
const (
	wawZone   = scw.ZonePlWaw1
	wawRegion = scw.RegionPlWaw

	wawClusterUUID      = "3c9e1f20-5a7b-4d6c-8e9f-a1b2c3d4e5f6"
	wawClusterShortID   = "z98aedc53"
	wawPrivateNetworkID = "7e8f9a0b-1c2d-4e3f-9a4b-5c6d7e8f9a0b"

	ticketClusterUUID      = "b4d2e6f8-0a1c-4e3b-9d5f-7a8c0e2b4d6f"
	ticketClusterShortID   = "z7fce20ca"
	ticketPrivateNetworkID = "0f1e2d3c-4b5a-4968-8776-655443322110"

	wawClusters = "GET /k8s/v1/regions/pl-waw/clusters"
)

var wawCluster = fakeCluster{
	ID:               wawClusterUUID,
	Name:             "qovery-scaleway-tests-waw",
	Tags:             []string{"ClusterId=" + wawClusterShortID},
	PrivateNetworkID: wawPrivateNetworkID,
}

// clusterTags are the tags the engine puts on a cluster's resources, with Scaleway's kapsule= tag on nodes.
func clusterTags(clusterUUID, shortID string, extra ...string) []string {
	return append([]string{"kapsule=" + clusterUUID, "ClusterId=" + shortID, "QoveryProduct=Kapsule"}, extra...)
}

func zonePassOptions() ScalewayOptions {
	return ScalewayOptions{Region: wawRegion, Zone: wawZone.String()}
}
