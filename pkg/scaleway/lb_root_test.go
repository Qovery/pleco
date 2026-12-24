package scaleway

import (
	"testing"

	"github.com/scaleway/scaleway-sdk-go/scw"
)

const (
	liveClusterUUID = "6f1c2a7e-4b1d-4c8e-9a51-0d2b7c3e8f10"
	goneClusterUUID = "9d3e5b21-7a4c-4f0e-b8d2-61c4e0a9f7b3"
	lbExpiredID     = "1a2b3c4d-0000-4000-8000-000000000001"
	lbExpiredID2    = "1a2b3c4d-0000-4000-8000-000000000002"
)

func TestLBPassListsAndDeletesInEachConfiguredZone(t *testing.T) {
	fake := newFakeScaleway(t)
	fake.handle("GET /k8s/v1/regions/fr-par/clusters", liveClusterList(fakeCluster{ID: liveClusterUUID, Name: "qovery-z11aa22bb"}))
	fake.handle("GET /lb/v1/zones/fr-par-1/lbs", lbList(fakeLB{ID: lbExpiredID, Name: "expired-1", Tags: []string{"ttl=3600"}, CreatedAt: hoursAgo(2)}))
	fake.handle("GET /lb/v1/zones/fr-par-2/lbs", lbList(fakeLB{ID: lbExpiredID2, Name: "expired-2", Tags: []string{"ttl=3600"}, CreatedAt: hoursAgo(2)}))
	fake.handle("DELETE /lb/v1/zones/{zone}/lbs/{id}", acceptLBDelete(t))

	DeleteExpiredLBs(fake.sessions(scw.RegionFrPar), ScalewayOptions{
		Region:   scw.RegionFrPar,
		Zones:    []scw.Zone{scw.ZoneFrPar1, scw.ZoneFrPar2},
		EnableLB: true,
	})

	for _, want := range []string{
		"GET /lb/v1/zones/fr-par-1/lbs",
		"GET /lb/v1/zones/fr-par-2/lbs",
		"DELETE /lb/v1/zones/fr-par-1/lbs/" + lbExpiredID,
		"DELETE /lb/v1/zones/fr-par-2/lbs/" + lbExpiredID2,
	} {
		if !fake.seen(want) {
			t.Errorf("missing request %q; requests sent: %v", want, fake.all())
		}
	}
}
