package scaleway

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/scaleway/scaleway-sdk-go/scw"
	"github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"

	"github.com/Qovery/pleco/pkg/common"
)

const (
	liveClusterUUID = "6f1c2a7e-4b1d-4c8e-9a51-0d2b7c3e8f10"
	goneClusterUUID = "9d3e5b21-7a4c-4f0e-b8d2-61c4e0a9f7b3"
	lbExpiredID     = "1a2b3c4d-0000-4000-8000-000000000001"
	lbExpiredID2    = "1a2b3c4d-0000-4000-8000-000000000002"
	lbOrphanID      = "1a2b3c4d-0000-4000-8000-000000000003"
	lbLiveID        = "1a2b3c4d-0000-4000-8000-000000000004"
	lbOrphanID2     = "1a2b3c4d-0000-4000-8000-000000000005"
)

var liveCluster = fakeCluster{ID: liveClusterUUID, Name: "qovery-z11aa22bb", Tags: []string{"ClusterId=z11aa22bb"}}

func lbPassOptions() ScalewayOptions {
	return ScalewayOptions{
		Region:         scw.RegionFrPar,
		Zones:          []scw.Zone{scw.ZoneFrPar1},
		EnableLB:       true,
		EnableLBOrphan: true,
	}
}

func lbDelete(zone, id string) string {
	return "DELETE /lb/v1/zones/" + zone + "/lbs/" + id
}

func deletes(f *fakeScaleway) []string {
	var out []string
	for _, r := range f.all() {
		if strings.HasPrefix(r, "DELETE ") {
			out = append(out, r)
		}
	}
	return out
}

func logged(hook *logtest.Hook, level logrus.Level, text string) int {
	n := 0
	for _, entry := range hook.AllEntries() {
		if entry.Level == level && strings.Contains(entry.Message, text) {
			n++
		}
	}
	return n
}

var (
	expiredLB = fakeLB{ID: lbExpiredID, Name: "expired", Tags: []string{"ttl=3600"}, CreatedAt: hoursAgo(2)}
	orphanLB  = fakeLB{ID: lbOrphanID, Name: "orphan", Tags: []string{"cluster=" + goneClusterUUID}, CreatedAt: hoursAgo(48)}
	liveLB    = fakeLB{ID: lbLiveID, Name: "live", Tags: []string{"cluster=" + liveClusterUUID, "ttl=3600"}, CreatedAt: hoursAgo(48)}
)

func TestLBPassListsAndDeletesInEachConfiguredZone(t *testing.T) {
	fake := newFakeScaleway(t)
	fake.handle("GET /k8s/v1/regions/fr-par/clusters", liveClusterList(liveCluster))
	fake.handle("GET /lb/v1/zones/fr-par-1/lbs", lbList(expiredLB))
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
		lbDelete("fr-par-1", lbExpiredID),
		lbDelete("fr-par-2", lbExpiredID2),
	} {
		if !fake.seen(want) {
			t.Errorf("missing request %q; requests sent: %v", want, fake.all())
		}
	}
}

func TestLBPassAsksTheOptionsRegionForClusters(t *testing.T) {
	fake := newFakeScaleway(t)
	fake.handle("GET /k8s/v1/regions/fr-par/clusters", liveClusterList(liveCluster))
	fake.handle("GET /lb/v1/zones/fr-par-1/lbs", lbList())

	DeleteExpiredLBs(fake.sessions(scw.RegionNlAms), lbPassOptions())

	if !fake.seen("GET /k8s/v1/regions/fr-par/clusters") {
		t.Errorf("cluster list not asked in fr-par; requests sent: %v", fake.all())
	}
}

func TestLBPassSkipsAZoneThatFailsToList(t *testing.T) {
	for _, status := range []int{http.StatusNotImplemented, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			hook := logtest.NewGlobal()
			fake := newFakeScaleway(t)
			fake.handle("GET /k8s/v1/regions/fr-par/clusters", liveClusterList(liveCluster))
			fake.handle("GET /lb/v1/zones/fr-par-1/lbs", failWith(status, "unknown service"))
			fake.handle("GET /lb/v1/zones/fr-par-2/lbs", lbList(expiredLB))
			fake.handle("DELETE /lb/v1/zones/{zone}/lbs/{id}", acceptLBDelete(t))
			options := lbPassOptions()
			options.Zones = []scw.Zone{scw.ZoneFrPar1, scw.ZoneFrPar2}

			DeleteExpiredLBs(fake.sessions(scw.RegionFrPar), options)

			if got := deletes(fake); len(got) != 1 || got[0] != lbDelete("fr-par-2", lbExpiredID) {
				t.Errorf("deletes = %v, want only the expired LB of fr-par-2", got)
			}
			if logged(hook, logrus.WarnLevel, "Can't list load balancers in zone fr-par-1") != 1 {
				t.Errorf("no Warn naming the product and the zone; log: %v", hook.AllEntries())
			}
		})
	}
}

func TestLBPassDeletesNothingWhenTheClusterListFails(t *testing.T) {
	tests := []struct {
		name     string
		clusters http.HandlerFunc
	}{
		{"error on the first page", failWith(http.StatusInternalServerError, "boom")},
		{"error on the second page", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("page") == "2" {
				failWith(http.StatusServiceUnavailable, "try later")(w, r)
				return
			}
			clusterPages(1, 2, liveCluster, fakeCluster{ID: goneClusterUUID})(w, r)
		}},
		{"fewer clusters than total_count", clusterPages(1, 3, liveCluster, fakeCluster{ID: goneClusterUUID})},
		{"a cluster with an empty id", liveClusterList(liveCluster, fakeCluster{ID: "", Name: "half-made"})},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := newFakeScaleway(t)
			fake.handle("GET /k8s/v1/regions/fr-par/clusters", tt.clusters)
			fake.handle("GET /lb/v1/zones/fr-par-1/lbs", lbList(expiredLB, orphanLB))

			DeleteExpiredLBs(fake.sessions(scw.RegionFrPar), lbPassOptions())

			if got := deletes(fake); len(got) != 0 {
				t.Errorf("deleted %v on a failed cluster list, want nothing (ttl candidates included)", got)
			}
		})
	}
}

func TestLBPassReadsEveryClusterPage(t *testing.T) {
	fake := newFakeScaleway(t)
	other := fakeCluster{ID: "0b6a9f42-1c3d-4e5f-8a7b-9c0d1e2f3a4b", Name: "qovery-z33cc44dd"}
	fake.handle("GET /k8s/v1/regions/fr-par/clusters", clusterPages(1, -1, other, liveCluster))
	fake.handle("GET /lb/v1/zones/fr-par-1/lbs", lbList(
		fakeLB{ID: lbLiveID, Name: "live", Tags: []string{"cluster=" + liveClusterUUID}, CreatedAt: hoursAgo(48)},
		orphanLB,
	))
	fake.handle("DELETE /lb/v1/zones/{zone}/lbs/{id}", acceptLBDelete(t))

	DeleteExpiredLBs(fake.sessions(scw.RegionFrPar), lbPassOptions())

	if got := deletes(fake); len(got) != 1 || got[0] != lbDelete("fr-par-1", lbOrphanID) {
		t.Errorf("deletes = %v, want only the orphan: the live cluster on page 2 spares its LB", got)
	}
}

func TestLBPassWithZeroLiveClusters(t *testing.T) {
	hook := logtest.NewGlobal()
	fake := newFakeScaleway(t)
	fake.handle("GET /k8s/v1/regions/fr-par/clusters", liveClusterList())
	fake.handle("GET /lb/v1/zones/fr-par-1/lbs", lbList(orphanLB))
	fake.handle("DELETE /lb/v1/zones/{zone}/lbs/{id}", acceptLBDelete(t))

	DeleteExpiredLBs(fake.sessions(scw.RegionFrPar), lbPassOptions())

	if !fake.seen(lbDelete("fr-par-1", lbOrphanID)) {
		t.Errorf("an empty, complete cluster list must leave the orphan a candidate; requests: %v", fake.all())
	}
	if logged(hook, logrus.WarnLevel, "region fr-par: 0 live clusters") != 1 {
		t.Errorf("want one Warn line for the empty region; log: %v", hook.AllEntries())
	}
}

func TestLBPassJudgesEveryLBOfAGoneCluster(t *testing.T) {
	fake := newFakeScaleway(t)
	fake.handle("GET /k8s/v1/regions/fr-par/clusters", liveClusterList(liveCluster))
	second := orphanLB
	second.ID, second.Name = lbOrphanID2, "orphan-2"
	fake.handle("GET /lb/v1/zones/fr-par-1/lbs", lbList(orphanLB, second, liveLB))
	fake.handle("DELETE /lb/v1/zones/{zone}/lbs/{id}", acceptLBDelete(t))

	DeleteExpiredLBs(fake.sessions(scw.RegionFrPar), lbPassOptions())

	for _, id := range []string{lbOrphanID, lbOrphanID2} {
		if fake.count(lbDelete("fr-par-1", id)) != 1 {
			t.Errorf("LB %s of the gone cluster not deleted once; requests: %v", id, fake.all())
		}
	}
	if fake.seen(lbDelete("fr-par-1", lbLiveID)) {
		t.Error("the live cluster's LB was deleted")
	}
}

func TestLBPassDeletesAnExpiredOrphanOnce(t *testing.T) {
	fake := newFakeScaleway(t)
	both := fakeLB{ID: lbExpiredID, Name: "both", Tags: []string{"cluster=" + goneClusterUUID, "ttl=3600"}, CreatedAt: hoursAgo(48)}
	fake.handle("GET /k8s/v1/regions/fr-par/clusters", liveClusterList(liveCluster))
	fake.handle("GET /lb/v1/zones/{zone}/lbs", lbList(both))
	fake.handle("DELETE /lb/v1/zones/{zone}/lbs/{id}", acceptLBDelete(t))
	options := lbPassOptions()
	options.Zones = []scw.Zone{scw.ZoneFrPar1, scw.ZoneFrPar2}

	DeleteExpiredLBs(fake.sessions(scw.RegionFrPar), options)

	if got := deletes(fake); len(got) != 1 {
		t.Errorf("deletes = %v, want the LB deleted exactly once", got)
	}
}

func TestLBPassInDryRunDeletesNothing(t *testing.T) {
	hook := logtest.NewGlobal()
	fake := newFakeScaleway(t)
	fake.handle("GET /k8s/v1/regions/fr-par/clusters", liveClusterList(liveCluster))
	fake.handle("GET /lb/v1/zones/fr-par-1/lbs", lbList(expiredLB, orphanLB))
	options := lbPassOptions()
	options.DryRun = true

	DeleteExpiredLBs(fake.sessions(scw.RegionFrPar), options)

	if got := deletes(fake); len(got) != 0 {
		t.Errorf("dry run deleted %v", got)
	}
	for _, id := range []string{lbExpiredID, lbOrphanID} {
		if logged(hook, logrus.InfoLevel, "Candidate: type=load_balancer id="+id) != 1 {
			t.Errorf("no candidate line for %s; log: %v", id, hook.AllEntries())
		}
	}
	if logged(hook, logrus.InfoLevel, "dry_run=true") != 2 {
		t.Errorf("candidate lines must say dry_run=true; log: %v", hook.AllEntries())
	}
}

func TestLBPassInDestroyMode(t *testing.T) {
	fake := newFakeScaleway(t)
	tagged := fakeLB{ID: lbExpiredID, Name: "tagged", Tags: []string{"environment=env-42"}, CreatedAt: hoursAgo(1)}
	taggedLive := fakeLB{ID: lbLiveID, Name: "tagged-live", Tags: []string{"environment=env-42", "cluster=" + liveClusterUUID}, CreatedAt: hoursAgo(1)}
	fake.handle("GET /k8s/v1/regions/fr-par/clusters", liveClusterList(liveCluster))
	fake.handle("GET /lb/v1/zones/fr-par-1/lbs", lbList(tagged, taggedLive, orphanLB))
	fake.handle("DELETE /lb/v1/zones/{zone}/lbs/{id}", acceptLBDelete(t))
	options := lbPassOptions()
	options.TagName, options.TagValue, options.IsDestroyingCommand = "environment", "env-42", true

	DeleteExpiredLBs(fake.sessions(scw.RegionFrPar), options)

	if got := deletes(fake); len(got) != 1 || got[0] != lbDelete("fr-par-1", lbExpiredID) {
		t.Errorf("deletes = %v, want only the tagged LB: no orphan pass, live cluster's LB spared", got)
	}
}

func TestJudgeLB(t *testing.T) {
	now := time.Now().UTC()
	live := newLiveClusters([]ScalewayCluster{{CloudProviderResource: common.CloudProviderResource{Identifier: liveClusterUUID}}})
	lbOnly := ScalewayOptions{EnableLB: true}
	orphanOnly := ScalewayOptions{EnableLBOrphan: true}
	both := ScalewayOptions{EnableLB: true, EnableLBOrphan: true}
	bothNoTTLCheck := ScalewayOptions{EnableLB: true, EnableLBOrphan: true, DisableTTLCheck: true}
	destroy := ScalewayOptions{EnableLB: true, EnableLBOrphan: true, IsDestroyingCommand: true, TagValue: "env-42"}
	destroyOrphanOnly := ScalewayOptions{EnableLBOrphan: true, IsDestroyingCommand: true, TagValue: "env-42"}

	newLB := func(age time.Duration, ttl int64, refs ...string) ScalewayLB {
		return ScalewayLB{
			CloudProviderResource: common.CloudProviderResource{Identifier: "lb", CreationDate: now.Add(-age), TTL: ttl},
			ClusterRefs:           refs,
		}
	}
	protected := func(l ScalewayLB) ScalewayLB { l.IsProtected = true; return l }
	tagged := func(l ScalewayLB) ScalewayLB { l.Tag = "env-42"; return l }
	noDate := func(l ScalewayLB) ScalewayLB { l.CreationDate = time.Time{}; return l }

	tests := []struct {
		name    string
		lb      ScalewayLB
		options ScalewayOptions
		want    bool
	}{
		{"no cluster= tag, no ttl", newLB(48*time.Hour, -1), both, false},
		{"no cluster= tag, expired ttl", newLB(2*time.Hour, 3600), both, true},
		{"no cluster= tag, expired ttl, lb off", newLB(2*time.Hour, 3600), orphanOnly, false},
		{"expired ttl, lb on, orphan off", newLB(2*time.Hour, 3600, goneClusterUUID), lbOnly, true},
		{"ttl not expired", newLB(2*time.Hour, 86400), lbOnly, false},
		{"ttl 0", newLB(48*time.Hour, 0), lbOnly, false},
		{"no ttl with disableTTLCheck", newLB(48*time.Hour, -1), bothNoTTLCheck, false},
		{"misshapen cluster= value, expired ttl", newLB(48*time.Hour, 3600, "z11aa22bb"), both, false},
		{"empty cluster= value, expired ttl", newLB(48*time.Hour, 3600, ""), both, false},
		{"live cluster, expired ttl", newLB(48*time.Hour, 3600, liveClusterUUID), both, false},
		{"live cluster in upper case, expired ttl", newLB(48*time.Hour, 3600, strings.ToUpper(liveClusterUUID)), both, false},
		{"one live and one gone cluster", newLB(48*time.Hour, -1, goneClusterUUID, liveClusterUUID), both, false},
		{"gone cluster, past the grace", newLB(25*time.Hour, -1, goneClusterUUID), orphanOnly, true},
		{"gone cluster, within the grace", newLB(23*time.Hour, -1, goneClusterUUID), both, false},
		{"gone cluster, orphan off", newLB(48*time.Hour, -1, goneClusterUUID), lbOnly, false},
		{"gone cluster, no creation date", noDate(newLB(0, -1, goneClusterUUID)), both, false},
		{"gone cluster, do_not_delete", protected(newLB(48*time.Hour, -1, goneClusterUUID)), both, false},
		{"expired ttl, do_not_delete", protected(newLB(2*time.Hour, 3600)), both, false},
		{"destroy mode, gone cluster, no tag", newLB(48*time.Hour, -1, goneClusterUUID), destroy, false},
		{"destroy mode, tag match", tagged(newLB(time.Hour, -1)), destroy, true},
		{"destroy mode, tag match, live cluster", tagged(newLB(time.Hour, -1, liveClusterUUID)), destroy, false},
		{"destroy mode, tag match, lb off", tagged(newLB(time.Hour, -1)), destroyOrphanOnly, false},
		{"destroy mode, tag match, do_not_delete", protected(tagged(newLB(time.Hour, -1))), destroy, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			options := tt.options
			reason, got := judgeLB(tt.lb, live, &options, now)
			if got != tt.want {
				t.Errorf("judgeLB() = %t (%s), want %t", got, reason, tt.want)
			}
		})
	}
}

func TestLBClusterRefsUseTheExactPrefix(t *testing.T) {
	got := getLbClusterRefs([]string{"kapsule-cluster=" + liveClusterUUID, "mycluster=x", "cluster=" + goneClusterUUID, "ttl=3600"})
	if len(got) != 1 || got[0] != goneClusterUUID {
		t.Errorf("getLbClusterRefs() = %v, want only %s", got, goneClusterUUID)
	}
}
