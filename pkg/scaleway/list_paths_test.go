package scaleway

import (
	"net/http"
	"testing"
	"time"

	"github.com/scaleway/scaleway-sdk-go/api/registry/v1"
	"github.com/scaleway/scaleway-sdk-go/api/vpc/v2"
	"github.com/scaleway/scaleway-sdk-go/scw"
	"github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
)

func registryList(namespaces ...map[string]any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"total_count": len(namespaces), "namespaces": namespaces})
	}
}

func namespace(id, name string) map[string]any {
	return map[string]any{
		"id": id, "name": name, "image_count": 3, "status": "ready", "region": "fr-par",
		"created_at": time.Now().Add(-72 * time.Hour).UTC().Format(time.RFC3339),
	}
}

func registryOptions() ScalewayOptions {
	return ScalewayOptions{Region: scw.RegionFrPar, Zone: "fr-par-1", EnableCR: true}
}

func TestRegistryPassDeletesNothingWhenTheClusterListFails(t *testing.T) {
	fake := newFakeScaleway(t)
	fake.handle("GET /k8s/v1/regions/fr-par/clusters", failWith(http.StatusInternalServerError, "boom"))
	fake.handle("GET /registry/v1/regions/fr-par/namespaces", registryList(namespace("ns-1", "z55ee66ff")))
	sessions := fake.sessions(scw.RegionFrPar)
	sessions.Namespace = registry.NewAPI(fake.client(scw.RegionFrPar))

	DeleteEmptyContainerRegistries(sessions, registryOptions())

	if got := deletes(fake); len(got) != 0 {
		t.Errorf("deleted %v on a failed cluster list", got)
	}
}

func TestRegistryPassToleratesAClusterNameWithoutDash(t *testing.T) {
	fake := newFakeScaleway(t)
	fake.handle("GET /k8s/v1/regions/fr-par/clusters", liveClusterList(
		fakeCluster{ID: goneClusterUUID, Name: "nodash"},
		fakeCluster{ID: liveClusterUUID, Name: "qovery-z11aa22bb"},
	))
	fake.handle("GET /registry/v1/regions/fr-par/namespaces", registryList(namespace("ns-live", "z11aa22bb"), namespace("ns-gone", "z55ee66ff")))
	fake.handle("DELETE /registry/v1/regions/fr-par/namespaces/{id}", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, namespace(r.PathValue("id"), "deleted"))
	})
	sessions := fake.sessions(scw.RegionFrPar)
	sessions.Namespace = registry.NewAPI(fake.client(scw.RegionFrPar))

	DeleteEmptyContainerRegistries(sessions, registryOptions())

	if got := deletes(fake); len(got) != 1 || got[0] != "DELETE /registry/v1/regions/fr-par/namespaces/ns-gone" {
		t.Errorf("deletes = %v, want only the registry of no live cluster", got)
	}
}

// Both fr-par zones clean the region's registries, so one of them can find a registry already gone.
func TestRegistryPassContinuesWhenADeleteFails(t *testing.T) {
	hook := logtest.NewGlobal()
	fake := newFakeScaleway(t)
	fake.handle("GET /k8s/v1/regions/fr-par/clusters", liveClusterList())
	fake.handle("GET /registry/v1/regions/fr-par/namespaces", registryList(namespace("ns-1", "z11aa22bb"), namespace("ns-2", "z55ee66ff")))
	fake.handle("DELETE /registry/v1/regions/fr-par/namespaces/{id}", failWith(http.StatusNotFound, "already deleted"))
	sessions := fake.sessions(scw.RegionFrPar)
	sessions.Namespace = registry.NewAPI(fake.client(scw.RegionFrPar))

	DeleteEmptyContainerRegistries(sessions, registryOptions())

	if got := deletes(fake); len(got) != 2 {
		t.Errorf("deletes = %v, want both registries tried", got)
	}
	for _, id := range []string{"ns-1", "ns-2"} {
		if logged(hook, logrus.ErrorLevel, "Can't delete container registry "+id+" in fr-par") != 1 {
			t.Errorf("want one Error naming %s; log: %v", id, hook.AllEntries())
		}
	}
}

func TestRegistryPassKeepsARegistryWithNoCreationDate(t *testing.T) {
	undated := map[string]any{"id": "ns-undated", "name": "z55ee66ff", "image_count": 0, "status": "ready", "region": "fr-par"}
	fake := newFakeScaleway(t)
	fake.handle("GET /k8s/v1/regions/fr-par/clusters", liveClusterList(fakeCluster{ID: liveClusterUUID, Name: "qovery-z11aa22bb"}))
	fake.handle("GET /registry/v1/regions/fr-par/namespaces", registryList(undated))
	sessions := fake.sessions(scw.RegionFrPar)
	sessions.Namespace = registry.NewAPI(fake.client(scw.RegionFrPar))

	DeleteEmptyContainerRegistries(sessions, registryOptions())

	if got := deletes(fake); len(got) != 0 {
		t.Errorf("deleted %v, want an undated registry kept", got)
	}
}

func TestClusterPassDeletesNothingWhenTheClusterListFails(t *testing.T) {
	fake := newFakeScaleway(t)
	fake.handle("GET /k8s/v1/regions/fr-par/clusters", clusterPages(1, 2, fakeCluster{ID: goneClusterUUID, Name: "old", Tags: []string{"ttl=60"}}))

	DeleteExpiredClusters(fake.sessions(scw.RegionFrPar), ScalewayOptions{Region: scw.RegionFrPar, Zone: "fr-par-1"})

	if got := deletes(fake); len(got) != 0 {
		t.Errorf("deleted %v on an incomplete cluster list", got)
	}
}

func TestClusterPassKeepsAClusterWithNoCreationDate(t *testing.T) {
	fake := newFakeScaleway(t)
	fake.handle("GET /k8s/v1/regions/fr-par/clusters", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"total_count": 1, "clusters": []map[string]any{{"id": goneClusterUUID, "name": "undated"}}})
	})

	DeleteExpiredClusters(fake.sessions(scw.RegionFrPar), ScalewayOptions{Region: scw.RegionFrPar, Zone: "fr-par-1", DisableTTLCheck: true})

	if got := deletes(fake); len(got) != 0 {
		t.Errorf("deleted %v, want an undated cluster kept", got)
	}
}

func TestListFailuresAreSkippedNotFatal(t *testing.T) {
	tests := []struct {
		name    string
		path    string
		warning string
		run     func(ScalewaySessions, ScalewayOptions)
	}{
		{"load balancer IPs", "GET /lb/v1/zones/fr-par-1/ips", "Can't list load balancer IPs in zone fr-par-1", DeleteOrphanIPAddresses},
		{"VPCs", "GET /vpc/v2/regions/fr-par/vpcs", "Can't list VPCs in region fr-par", DeleteExpiredVPCs},
		{"private networks", "GET /vpc/v2/regions/fr-par/private-networks", "Can't list private networks in region fr-par", DeleteExpiredPrivateNetworks},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hook := logtest.NewGlobal()
			fake := newFakeScaleway(t)
			fake.handle(tt.path, failWith(http.StatusInternalServerError, "boom"))
			sessions := fake.sessions(scw.RegionFrPar)
			sessions.Network = vpc.NewAPI(fake.client(scw.RegionFrPar))

			tt.run(sessions, ScalewayOptions{Region: scw.RegionFrPar, Zone: "fr-par-1"})

			if logged(hook, logrus.WarnLevel, tt.warning) != 1 {
				t.Errorf("want one Warn %q; log: %v", tt.warning, hook.AllEntries())
			}
			if got := deletes(fake); len(got) != 0 {
				t.Errorf("deleted %v after a failed list", got)
			}
		})
	}
}

func TestNetworkPassesKeepAResourceWithNoCreationDate(t *testing.T) {
	undated := func(key string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{"total_count": 1, key: []map[string]any{{"id": "res-1", "name": "undated"}}})
		}
	}
	fake := newFakeScaleway(t)
	fake.handle("GET /vpc/v2/regions/fr-par/vpcs", undated("vpcs"))
	fake.handle("GET /vpc/v2/regions/fr-par/private-networks", undated("private_networks"))
	sessions := ScalewaySessions{Network: vpc.NewAPI(fake.client(scw.RegionFrPar))}
	options := ScalewayOptions{Region: scw.RegionFrPar, Zone: "fr-par-1", DisableTTLCheck: true}

	DeleteExpiredVPCs(sessions, options)
	DeleteExpiredPrivateNetworks(sessions, options)

	if got := deletes(fake); len(got) != 0 {
		t.Errorf("deleted %v, want undated resources kept", got)
	}
}
