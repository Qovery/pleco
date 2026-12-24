package scaleway

import (
	"net/http"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"

	"github.com/Qovery/pleco/pkg/common"
)

const (
	gatewayTicketID      = "7a1c3d4e-0000-4000-8000-000000000001"
	gatewayLiveID        = "7a1c3d4e-0000-4000-8000-000000000002"
	gatewayYoungID       = "7a1c3d4e-0000-4000-8000-000000000003"
	gatewayNetworkID     = "8b2d4e5f-0000-4000-8000-000000000001"
	gatewayNetworkID2    = "8b2d4e5f-0000-4000-8000-000000000002"
	gatewayLiveNetworkID = "8b2d4e5f-0000-4000-8000-000000000003"
)

func gatewayDelete(zone, id string) string {
	return "DELETE /vpc-gw/v2/zones/" + zone + "/gateways/" + id
}

func gatewayNetworkDelete(zone, id string) string {
	return "DELETE /vpc-gw/v2/zones/" + zone + "/gateway-networks/" + id
}

var (
	ticketGateway = fakeGateway{
		ID: gatewayTicketID, Name: "pgw_" + ticketClusterShortID, CreatedAt: hoursAgo(72),
		Tags:     []string{"ClusterId=" + ticketClusterShortID, "QoveryProduct=Kapsule", creationDateTag(hoursAgo(72))},
		Networks: []fakeGatewayNetwork{{ID: gatewayNetworkID, PrivateNetworkID: ticketPrivateNetworkID}},
	}
	liveGateway = fakeGateway{
		ID: gatewayLiveID, Name: "pgw_" + wawClusterShortID, CreatedAt: hoursAgo(72),
		Tags:     []string{"ClusterId=" + wawClusterShortID, "QoveryProduct=Kapsule"},
		Networks: []fakeGatewayNetwork{{ID: gatewayLiveNetworkID, PrivateNetworkID: wawPrivateNetworkID}},
	}
)

func gatewayOptions() ScalewayOptions {
	options := zonePassOptions()
	options.EnableGateway = true
	return options
}

func TestGatewayPassDeletesTheTicketsGatewayNetworkFirst(t *testing.T) {
	fake := newFakeScaleway(t)
	fake.handle(wawClusters, liveClusterList(wawCluster))
	fake.handle("GET /vpc-gw/v2/zones/pl-waw-1/gateways", gatewayList(t, ticketGateway, liveGateway))
	fake.handle("DELETE /vpc-gw/v2/zones/{zone}/gateway-networks/{id}", acceptGatewayNetworkDelete)
	fake.handle("DELETE /vpc-gw/v2/zones/{zone}/gateways/{id}", acceptGatewayDelete(t))

	DeleteOrphanGateways(fake.zoneSessions(wawZone), gatewayOptions())

	want := []string{gatewayNetworkDelete("pl-waw-1", gatewayNetworkID), gatewayDelete("pl-waw-1", gatewayTicketID)}
	if got := deletes(fake); len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("deletes = %v, want %v: the ticket's gateway network, then the gateway; the live one kept", got, want)
	}
	if fake.index("GET /vpc-gw/v2/zones/pl-waw-1/gateways") > fake.index(wawClusters) {
		t.Errorf("cluster snapshot taken before the gateways were listed; requests: %v", fake.all())
	}
}

func TestGatewayPassStopsAtTheFirstError(t *testing.T) {
	twoNetworks := ticketGateway
	twoNetworks.Networks = []fakeGatewayNetwork{{ID: gatewayNetworkID}, {ID: gatewayNetworkID2}}
	fake := newFakeScaleway(t)
	fake.handle(wawClusters, liveClusterList(wawCluster))
	fake.handle("GET /vpc-gw/v2/zones/pl-waw-1/gateways", gatewayList(t, twoNetworks))
	fake.handle("DELETE /vpc-gw/v2/zones/{zone}/gateway-networks/{id}", failWith(http.StatusConflict, "resource is in a transient state"))

	DeleteOrphanGateways(fake.zoneSessions(wawZone), gatewayOptions())

	if got := deletes(fake); len(got) != 1 || got[0] != gatewayNetworkDelete("pl-waw-1", gatewayNetworkID) {
		t.Errorf("deletes = %v, want only the first gateway network: no second network, no gateway", got)
	}
}

func TestGatewayPassReadsEveryPage(t *testing.T) {
	fake := newFakeScaleway(t)
	fake.handle(wawClusters, liveClusterList(wawCluster))
	fake.handle("GET /vpc-gw/v2/zones/pl-waw-1/gateways", gatewayPages(t, 1, liveGateway, ticketGateway))
	fake.handle("DELETE /vpc-gw/v2/zones/{zone}/gateway-networks/{id}", acceptGatewayNetworkDelete)
	fake.handle("DELETE /vpc-gw/v2/zones/{zone}/gateways/{id}", acceptGatewayDelete(t))

	DeleteOrphanGateways(fake.zoneSessions(wawZone), gatewayOptions())

	if !fake.seen(gatewayDelete("pl-waw-1", gatewayTicketID)) {
		t.Errorf("the gateway on page 2 was not judged; requests: %v", fake.all())
	}
}

func TestGatewayPassDeletesNothingWhenTheClusterListFails(t *testing.T) {
	for name, clusters := range map[string]http.HandlerFunc{
		"error":      failWith(http.StatusInternalServerError, "boom"),
		"short list": clusterPages(1, 2, wawCluster),
	} {
		t.Run(name, func(t *testing.T) {
			fake := newFakeScaleway(t)
			fake.handle(wawClusters, clusters)
			fake.handle("GET /vpc-gw/v2/zones/pl-waw-1/gateways", gatewayList(t, ticketGateway))

			DeleteOrphanGateways(fake.zoneSessions(wawZone), gatewayOptions())

			if got := deletes(fake); len(got) != 0 {
				t.Errorf("deleted %v on a failed cluster list", got)
			}
		})
	}
}

func TestGatewayPassSkipsAZoneThatFailsToList(t *testing.T) {
	for _, status := range []int{http.StatusNotImplemented, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			hook := logtest.NewGlobal()
			fake := newFakeScaleway(t)
			fake.handle("GET /vpc-gw/v2/zones/pl-waw-1/gateways", failWith(status, "unknown service"))

			DeleteOrphanGateways(fake.zoneSessions(wawZone), gatewayOptions())

			if got := deletes(fake); len(got) != 0 {
				t.Errorf("deleted %v", got)
			}
			if logged(hook, logrus.WarnLevel, "Can't list public gateways in zone pl-waw-1") != 1 {
				t.Errorf("no Warn naming the product and the zone; log: %v", hook.AllEntries())
			}
		})
	}
}

func TestGatewayPassInDryRunDeletesNothing(t *testing.T) {
	hook := logtest.NewGlobal()
	fake := newFakeScaleway(t)
	fake.handle(wawClusters, liveClusterList(wawCluster))
	fake.handle("GET /vpc-gw/v2/zones/pl-waw-1/gateways", gatewayList(t, ticketGateway))
	options := gatewayOptions()
	options.DryRun = true

	DeleteOrphanGateways(fake.zoneSessions(wawZone), options)

	if got := deletes(fake); len(got) != 0 {
		t.Errorf("dry run deleted %v", got)
	}
	if logged(hook, logrus.InfoLevel, "Candidate: type=gateway id="+gatewayTicketID) != 1 || logged(hook, logrus.InfoLevel, "dry_run=true") != 1 ||
		logged(hook, logrus.InfoLevel, "cluster="+ticketClusterShortID+" live_clusters=1") != 1 {
		t.Errorf("want one candidate line with dry_run=true; log: %v", hook.AllEntries())
	}
}

func TestGatewayPassInDestroyModeDeletesNothing(t *testing.T) {
	fake := newFakeScaleway(t)
	tagged := ticketGateway
	tagged.Tags = append(append([]string{}, ticketGateway.Tags...), "environment=env-42")
	fake.handle(wawClusters, liveClusterList(wawCluster))
	fake.handle("GET /vpc-gw/v2/zones/pl-waw-1/gateways", gatewayList(t, tagged))
	options := gatewayOptions()
	options.TagName, options.TagValue, options.IsDestroyingCommand = "environment", "env-42", true

	DeleteOrphanGateways(fake.zoneSessions(wawZone), options)

	if got := deletes(fake); len(got) != 0 {
		t.Errorf("destroy mode deleted %v", got)
	}
}

func TestJudgeGateway(t *testing.T) {
	now := time.Now().UTC()
	live := newLiveClusters([]ScalewayCluster{
		{
			CloudProviderResource: common.CloudProviderResource{Identifier: wawClusterUUID},
			Name:                  "qovery-scaleway-tests-waw",
			ClusterId:             wawClusterShortID,
			PrivateNetworkID:      wawPrivateNetworkID,
		},
		{CloudProviderResource: common.CloudProviderResource{Identifier: liveClusterUUID}, Name: "qovery-z11aa22bb"},
	})
	enabled := ScalewayOptions{EnableGateway: true}
	destroy := ScalewayOptions{EnableGateway: true, IsDestroyingCommand: true, TagValue: "env-42"}

	newGateway := func(name string, age time.Duration, clusterIDs []string, privateNetworks ...string) ScalewayGateway {
		gateway := ScalewayGateway{
			CloudProviderResource: common.CloudProviderResource{Identifier: "gateway", CreationDate: now.Add(-age), TTL: -1},
			Name:                  name,
			ClusterIDRefs:         clusterIDs,
		}
		for _, pn := range privateNetworks {
			gateway.GatewayNetworks = append(gateway.GatewayNetworks, ScalewayGatewayNetwork{ID: "gn", PrivateNetworkID: pn})
		}
		return gateway
	}
	ticket := func(age time.Duration, privateNetworks ...string) ScalewayGateway {
		return newGateway("pgw_"+ticketClusterShortID, age, []string{ticketClusterShortID}, privateNetworks...)
	}
	protected := func(g ScalewayGateway) ScalewayGateway { g.IsProtected = true; return g }
	tagged := func(g ScalewayGateway) ScalewayGateway { g.Tag = "env-42"; return g }
	noDate := func(g ScalewayGateway) ScalewayGateway { g.CreationDate = time.Time{}; return g }

	tests := []struct {
		name    string
		gateway ScalewayGateway
		want    bool
		options ScalewayOptions
	}{
		{"ticket's gateway, cluster gone", ticket(72*time.Hour, ticketPrivateNetworkID), true, enabled},
		{"cluster gone, no gateway network", ticket(72 * time.Hour), true, enabled},
		{"cluster gone, past the grace", ticket(25 * time.Hour), true, enabled},
		{"cluster gone, within the grace", ticket(23 * time.Hour), false, enabled},
		{"cluster gone, no creation date", noDate(ticket(0)), false, enabled},
		{"cluster gone, do_not_delete", protected(ticket(72 * time.Hour)), false, enabled},
		{"destroy mode, tag match", tagged(ticket(72 * time.Hour)), false, destroy},
		{"live cluster's ClusterId", newGateway("pgw_"+wawClusterShortID, 72*time.Hour, []string{wawClusterShortID}), false, enabled},
		{"live cluster's name contains the id", newGateway("pgw_z11aa22bb", 72*time.Hour, []string{"z11aa22bb"}), false, enabled},
		{"attached to a live cluster's private network", ticket(72*time.Hour, ticketPrivateNetworkID, wawPrivateNetworkID), false, enabled},
		{"not a pgw_ name", newGateway("my-gateway", 72*time.Hour, []string{ticketClusterShortID}), false, enabled},
		{"pgw_ name with a misshapen id", newGateway("pgw_qovery", 72*time.Hour, []string{"qovery"}), false, enabled},
		{"pgw_ name with an empty id", newGateway("pgw_", 72*time.Hour, []string{""}), false, enabled},
		{"no ClusterId= tag", newGateway("pgw_"+ticketClusterShortID, 72*time.Hour, nil), false, enabled},
		{"ClusterId= tag not the name's id", newGateway("pgw_"+ticketClusterShortID, 72*time.Hour, []string{"z0000aaaa"}), false, enabled},
		{"two ClusterId= tags, one not the name's", newGateway("pgw_"+ticketClusterShortID, 72*time.Hour, []string{ticketClusterShortID, "z0000aaaa"}), false, enabled},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			options := tt.options
			reason, got := judgeGateway(tt.gateway, live, &options, now)
			if got != tt.want {
				t.Errorf("judgeGateway() = %t (%s), want %t", got, reason, tt.want)
			}
		})
	}
}
