package scaleway

import (
	"net/http"
	"testing"

	"github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"

	"github.com/Qovery/pleco/pkg/common"
)

const (
	ipTicketID1  = "6f0b2c3d-0000-4000-8000-000000000001"
	ipTicketID2  = "6f0b2c3d-0000-4000-8000-000000000002"
	ipLiveID     = "6f0b2c3d-0000-4000-8000-000000000003"
	ipAttachedID = "6f0b2c3d-0000-4000-8000-000000000004"
	ipUntaggedID = "6f0b2c3d-0000-4000-8000-000000000005"
	ipBadTagID   = "6f0b2c3d-0000-4000-8000-000000000006"
)

func ipDelete(zone, id string) string {
	return "DELETE /instance/v1/zones/" + zone + "/ips/" + id
}

var (
	ticketIP1  = fakeInstanceIP{ID: ipTicketID1, Address: "192.0.2.11", Tags: clusterTags(ticketClusterUUID, ticketClusterShortID)}
	ticketIP2  = fakeInstanceIP{ID: ipTicketID2, Address: "192.0.2.12", Tags: []string{"kapsule=" + ticketClusterUUID}}
	liveIP     = fakeInstanceIP{ID: ipLiveID, Address: "192.0.2.13", Tags: clusterTags(wawClusterUUID, wawClusterShortID)}
	attachedIP = fakeInstanceIP{ID: ipAttachedID, Address: "192.0.2.14", ServerID: serverTicketNodeID, Tags: clusterTags(ticketClusterUUID, ticketClusterShortID)}
	untaggedIP = fakeInstanceIP{ID: ipUntaggedID, Address: "192.0.2.15"}
	badTagIP   = fakeInstanceIP{ID: ipBadTagID, Address: "192.0.2.16", Tags: []string{"kapsule=" + ticketClusterShortID}}
)

func instanceIPOptions() ScalewayOptions {
	options := zonePassOptions()
	options.EnableInstanceIP = true
	return options
}

func TestInstanceIPPassReleasesTheTicketsDetachedIPsOnly(t *testing.T) {
	fake := newFakeScaleway(t)
	fake.handle(wawClusters, liveClusterList(wawCluster))
	fake.handle("GET /instance/v1/zones/pl-waw-1/ips", instanceIPList(ticketIP1, ticketIP2, liveIP, attachedIP, untaggedIP, badTagIP))
	fake.handle("DELETE /instance/v1/zones/{zone}/ips/{id}", acceptDelete)

	DeleteDetachedInstanceIPs(fake.zoneSessions(wawZone), instanceIPOptions())

	got := deletes(fake)
	if len(got) != 2 || !fake.seen(ipDelete("pl-waw-1", ipTicketID1)) || !fake.seen(ipDelete("pl-waw-1", ipTicketID2)) {
		t.Errorf("deletes = %v, want only the two detached IPs of the gone cluster", got)
	}
	if fake.index("GET /instance/v1/zones/pl-waw-1/ips") > fake.index(wawClusters) {
		t.Errorf("cluster snapshot taken before the IPs were listed; requests: %v", fake.all())
	}
}

func TestInstanceIPPassDeletesNothingWhenTheClusterListFails(t *testing.T) {
	for name, clusters := range map[string]http.HandlerFunc{
		"error":      failWith(http.StatusInternalServerError, "boom"),
		"short list": clusterPages(1, 2, wawCluster),
	} {
		t.Run(name, func(t *testing.T) {
			fake := newFakeScaleway(t)
			fake.handle(wawClusters, clusters)
			fake.handle("GET /instance/v1/zones/pl-waw-1/ips", instanceIPList(ticketIP1))

			DeleteDetachedInstanceIPs(fake.zoneSessions(wawZone), instanceIPOptions())

			if got := deletes(fake); len(got) != 0 {
				t.Errorf("released %v on a failed cluster list", got)
			}
		})
	}
}

func TestInstanceIPPassSkipsAZoneThatFailsToList(t *testing.T) {
	for _, status := range []int{http.StatusNotImplemented, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			hook := logtest.NewGlobal()
			fake := newFakeScaleway(t)
			fake.handle("GET /instance/v1/zones/pl-waw-1/ips", failWith(status, "unknown service"))

			DeleteDetachedInstanceIPs(fake.zoneSessions(wawZone), instanceIPOptions())

			if got := deletes(fake); len(got) != 0 {
				t.Errorf("released %v", got)
			}
			if logged(hook, logrus.WarnLevel, "Can't list instance IPs in zone pl-waw-1") != 1 {
				t.Errorf("no Warn naming the product and the zone; log: %v", hook.AllEntries())
			}
		})
	}
}

func TestInstanceIPPassInDryRunReleasesNothing(t *testing.T) {
	hook := logtest.NewGlobal()
	fake := newFakeScaleway(t)
	fake.handle(wawClusters, liveClusterList(wawCluster))
	fake.handle("GET /instance/v1/zones/pl-waw-1/ips", instanceIPList(ticketIP1))
	options := instanceIPOptions()
	options.DryRun = true

	DeleteDetachedInstanceIPs(fake.zoneSessions(wawZone), options)

	if got := deletes(fake); len(got) != 0 {
		t.Errorf("dry run released %v", got)
	}
	if logged(hook, logrus.InfoLevel, "Candidate: type=instance_ip id="+ipTicketID1) != 1 || logged(hook, logrus.InfoLevel, "dry_run=true") != 1 ||
		logged(hook, logrus.InfoLevel, "cluster="+ticketClusterUUID+","+ticketClusterShortID+" live_clusters=1") != 1 {
		t.Errorf("want one candidate line with dry_run=true; log: %v", hook.AllEntries())
	}
}

func TestInstanceIPPassInDestroyModeReleasesNothing(t *testing.T) {
	fake := newFakeScaleway(t)
	fake.handle(wawClusters, liveClusterList(wawCluster))
	fake.handle("GET /instance/v1/zones/pl-waw-1/ips", instanceIPList(ticketIP1))
	options := instanceIPOptions()
	options.TagName, options.TagValue, options.IsDestroyingCommand = "environment", "env-42", true

	DeleteDetachedInstanceIPs(fake.zoneSessions(wawZone), options)

	if got := deletes(fake); len(got) != 0 {
		t.Errorf("destroy mode released %v", got)
	}
}

func TestJudgeInstanceIP(t *testing.T) {
	live := newLiveClusters([]ScalewayCluster{{
		CloudProviderResource: common.CloudProviderResource{Identifier: wawClusterUUID},
		ClusterId:             wawClusterShortID,
	}})
	enabled := ScalewayOptions{EnableInstanceIP: true}
	destroy := ScalewayOptions{EnableInstanceIP: true, IsDestroyingCommand: true, TagValue: "env-42"}

	detached := func(kapsule []string, clusterIDs []string) ScalewayInstanceIP {
		return ScalewayInstanceIP{ID: "ip", KapsuleRefs: kapsule, ClusterIDRefs: clusterIDs}
	}
	attached := func(ip ScalewayInstanceIP) ScalewayInstanceIP { ip.Attached, ip.ServerID = true, "server"; return ip }
	protected := func(ip ScalewayInstanceIP) ScalewayInstanceIP { ip.IsProtected = true; return ip }
	gone := []string{ticketClusterUUID}

	tests := []struct {
		name    string
		ip      ScalewayInstanceIP
		options ScalewayOptions
		want    bool
	}{
		{"detached, cluster gone", detached(gone, nil), enabled, true},
		{"detached, cluster gone, gone ClusterId", detached(gone, []string{ticketClusterShortID}), enabled, true},
		{"attached, cluster gone", attached(detached(gone, nil)), enabled, false},
		{"detached, no kapsule= tag", detached(nil, nil), enabled, false},
		{"detached, ClusterId= only", detached(nil, []string{ticketClusterShortID}), enabled, false},
		{"detached, misshapen kapsule= value", detached([]string{ticketClusterShortID}, nil), enabled, false},
		{"detached, empty kapsule= value", detached([]string{""}, nil), enabled, false},
		{"detached, live cluster", detached([]string{wawClusterUUID}, nil), enabled, false},
		{"detached, gone kapsule, live ClusterId", detached(gone, []string{wawClusterShortID}), enabled, false},
		{"detached, cluster gone, do_not_delete", protected(detached(gone, nil)), enabled, false},
		{"destroy mode", detached(gone, nil), destroy, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			options := tt.options
			reason, got := judgeInstanceIP(tt.ip, live, &options)
			if got != tt.want {
				t.Errorf("judgeInstanceIP() = %t (%s), want %t", got, reason, tt.want)
			}
		})
	}
}
