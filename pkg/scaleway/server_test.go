package scaleway

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/scaleway/scaleway-sdk-go/api/instance/v1"
	"github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"

	"github.com/Qovery/pleco/pkg/common"
)

const (
	serverTicketNodeID = "5e0a1b2c-0000-4000-8000-000000000001"
	serverLiveNodeID   = "5e0a1b2c-0000-4000-8000-000000000002"
	serverRunningID    = "5e0a1b2c-0000-4000-8000-000000000003"
	serverNoTTLID      = "5e0a1b2c-0000-4000-8000-000000000004"
)

func serverDelete(zone, id string) string {
	return "DELETE /instance/v1/zones/" + zone + "/servers/" + id
}

func creationDateTag(t *time.Time) string {
	return "creationDate=" + t.Format(time.RFC3339)
}

var (
	ticketNode = fakeServer{
		ID: serverTicketNodeID, Name: "scw-qovery-z7fce20ca-default-1", State: "stopped", Type: "DEV1-L",
		Tags: clusterTags(ticketClusterUUID, ticketClusterShortID, "ttl=7200", creationDateTag(hoursAgo(3))), CreatedAt: hoursAgo(3),
	}
	liveNode = fakeServer{
		ID: serverLiveNodeID, Name: "scw-qovery-scaleway-tests-waw-default-1", State: "stopped", Type: "DEV1-L",
		Tags: clusterTags(wawClusterUUID, wawClusterShortID, "ttl=7200", creationDateTag(hoursAgo(3))), CreatedAt: hoursAgo(3),
	}
	runningNode = fakeServer{
		ID: serverRunningID, Name: "running", State: "running", Type: "DEV1-L",
		Tags: clusterTags(ticketClusterUUID, ticketClusterShortID, "ttl=7200"), CreatedAt: hoursAgo(3),
	}
	stoppedNoTTL = fakeServer{
		ID: serverNoTTLID, Name: "no-ttl", State: "stopped", Type: "DEV1-L",
		Tags: clusterTags(ticketClusterUUID, ticketClusterShortID), CreatedAt: hoursAgo(72),
	}
)

func serverOptions() ScalewayOptions {
	options := zonePassOptions()
	options.EnableServer = true
	return options
}

func TestServerPassDeletesTheTicketsStoppedNodeOnly(t *testing.T) {
	hook := logtest.NewGlobal()
	fake := newFakeScaleway(t)
	fake.handle(wawClusters, liveClusterList(wawCluster))
	fake.handle("GET /instance/v1/zones/pl-waw-1/servers", serverList(ticketNode, liveNode, runningNode, stoppedNoTTL))
	fake.handle("DELETE /instance/v1/zones/{zone}/servers/{id}", acceptDelete)
	options := serverOptions()
	options.DisableTTLCheck = true

	DeleteStoppedServers(fake.zoneSessions(wawZone), options)

	if got := deletes(fake); len(got) != 1 || got[0] != serverDelete("pl-waw-1", serverTicketNodeID) {
		t.Errorf("deletes = %v, want only the stopped node of the gone cluster", got)
	}
	if fake.index("GET /instance/v1/zones/pl-waw-1/servers") > fake.index(wawClusters) {
		t.Errorf("cluster snapshot taken before the servers were listed; requests: %v", fake.all())
	}
	if logged(hook, logrus.WarnLevel, "TTL tag is missing") != 0 {
		t.Errorf("a server with no ttl must not reach the ttl check; log: %v", hook.AllEntries())
	}
	if logged(hook, logrus.InfoLevel, "Candidate: type=server id="+serverTicketNodeID) != 1 ||
		logged(hook, logrus.InfoLevel, "cluster="+ticketClusterUUID+","+ticketClusterShortID+" live_clusters=1") != 1 {
		t.Errorf("no candidate line naming the ticket's cluster and the live count; log: %v", hook.AllEntries())
	}
}

func TestServerPassCountsTheTTLFromTheLaterDate(t *testing.T) {
	tagLater := fakeServer{ID: serverTicketNodeID, Name: "tag-later", State: "stopped",
		Tags: []string{"ttl=7200", creationDateTag(hoursAgo(1))}, CreatedAt: hoursAgo(3)}
	apiLater := fakeServer{ID: serverLiveNodeID, Name: "api-later", State: "stopped",
		Tags: []string{"ttl=7200", creationDateTag(hoursAgo(3))}, CreatedAt: hoursAgo(1)}
	fake := newFakeScaleway(t)
	fake.handle(wawClusters, liveClusterList(wawCluster))
	fake.handle("GET /instance/v1/zones/pl-waw-1/servers", serverList(tagLater, apiLater))

	DeleteStoppedServers(fake.zoneSessions(wawZone), serverOptions())

	if got := deletes(fake); len(got) != 0 {
		t.Errorf("deleted %v; the ttl counts from the later of the creationDate tag and the API date", got)
	}
}

func TestServerPassDeletesNothingWhenTheClusterListFails(t *testing.T) {
	for name, clusters := range map[string]http.HandlerFunc{
		"error":      failWith(http.StatusInternalServerError, "boom"),
		"short list": clusterPages(1, 2, wawCluster),
		"empty id":   liveClusterList(wawCluster, fakeCluster{ID: "", Name: "half-made"}),
	} {
		t.Run(name, func(t *testing.T) {
			fake := newFakeScaleway(t)
			fake.handle(wawClusters, clusters)
			fake.handle("GET /instance/v1/zones/pl-waw-1/servers", serverList(ticketNode))

			DeleteStoppedServers(fake.zoneSessions(wawZone), serverOptions())

			if got := deletes(fake); len(got) != 0 {
				t.Errorf("deleted %v on a failed cluster list", got)
			}
		})
	}
}

func TestServerPassSkipsAZoneThatFailsToList(t *testing.T) {
	for _, status := range []int{http.StatusNotImplemented, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			hook := logtest.NewGlobal()
			fake := newFakeScaleway(t)
			fake.handle("GET /instance/v1/zones/pl-waw-1/servers", failWith(status, "unknown service"))

			DeleteStoppedServers(fake.zoneSessions(wawZone), serverOptions())

			if got := deletes(fake); len(got) != 0 {
				t.Errorf("deleted %v", got)
			}
			if logged(hook, logrus.WarnLevel, "Can't list servers in zone pl-waw-1") != 1 {
				t.Errorf("no Warn naming the product and the zone; log: %v", hook.AllEntries())
			}
		})
	}
}

func TestServerPassInDryRunDeletesNothing(t *testing.T) {
	hook := logtest.NewGlobal()
	fake := newFakeScaleway(t)
	fake.handle(wawClusters, liveClusterList(wawCluster))
	fake.handle("GET /instance/v1/zones/pl-waw-1/servers", serverList(ticketNode))
	options := serverOptions()
	options.DryRun = true

	DeleteStoppedServers(fake.zoneSessions(wawZone), options)

	if got := deletes(fake); len(got) != 0 {
		t.Errorf("dry run deleted %v", got)
	}
	if logged(hook, logrus.InfoLevel, "Candidate: type=server id="+serverTicketNodeID) != 1 || logged(hook, logrus.InfoLevel, "dry_run=true") != 1 {
		t.Errorf("want one candidate line with dry_run=true; log: %v", hook.AllEntries())
	}
}

func TestServerPassInDestroyModeDeletesNothing(t *testing.T) {
	fake := newFakeScaleway(t)
	tagged := ticketNode
	tagged.Tags = append(append([]string{}, ticketNode.Tags...), "environment=env-42")
	fake.handle(wawClusters, liveClusterList(wawCluster))
	fake.handle("GET /instance/v1/zones/pl-waw-1/servers", serverList(tagged))
	options := serverOptions()
	options.TagName, options.TagValue, options.IsDestroyingCommand = "environment", "env-42", true

	DeleteStoppedServers(fake.zoneSessions(wawZone), options)

	if got := deletes(fake); len(got) != 0 {
		t.Errorf("destroy mode deleted %v", got)
	}
}

func TestJudgeServer(t *testing.T) {
	now := time.Now().UTC()
	live := newLiveClusters([]ScalewayCluster{{
		CloudProviderResource: common.CloudProviderResource{Identifier: wawClusterUUID},
		Name:                  "qovery-scaleway-tests-waw",
		ClusterId:             wawClusterShortID,
	}})
	enabled := ScalewayOptions{EnableServer: true}
	noTTLCheck := ScalewayOptions{EnableServer: true, DisableTTLCheck: true}
	destroy := ScalewayOptions{EnableServer: true, IsDestroyingCommand: true, TagValue: "env-42"}

	newServer := func(state instance.ServerState, age time.Duration, ttl int64, kapsule []string, clusterIDs []string) ScalewayServer {
		return ScalewayServer{
			CloudProviderResource: common.CloudProviderResource{Identifier: "server", CreationDate: now.Add(-age), TTL: ttl},
			State:                 state,
			KapsuleRefs:           kapsule,
			ClusterIDRefs:         clusterIDs,
		}
	}
	gone := func(state instance.ServerState, age time.Duration, ttl int64) ScalewayServer {
		return newServer(state, age, ttl, []string{ticketClusterUUID}, []string{ticketClusterShortID})
	}
	stopped := instance.ServerStateStopped
	apiProtected := func(s ScalewayServer) ScalewayServer { s.APIProtected = true; return s }
	doNotDelete := func(s ScalewayServer) ScalewayServer { s.IsProtected = true; return s }
	tagged := func(s ScalewayServer) ScalewayServer { s.Tag = "env-42"; return s }
	noDate := func(s ScalewayServer) ScalewayServer { s.CreationDate = time.Time{}; return s }

	tests := []struct {
		name    string
		server  ScalewayServer
		options ScalewayOptions
		want    bool
	}{
		{"stopped node of a gone cluster, ttl expired", gone(stopped, 3*time.Hour, 7200), enabled, true},
		{"stopped, ttl expired, no cluster tag", newServer(stopped, 3*time.Hour, 7200, nil, nil), enabled, true},
		{"running, ttl expired", gone(instance.ServerStateRunning, 3*time.Hour, 7200), enabled, false},
		{"stopped in place, ttl expired", gone(instance.ServerStateStoppedInPlace, 3*time.Hour, 7200), enabled, false},
		{"stopping, ttl expired", gone(instance.ServerStateStopping, 3*time.Hour, 7200), enabled, false},
		{"stopped, no ttl", gone(stopped, 72*time.Hour, -1), enabled, false},
		{"stopped, no ttl, disableTTLCheck", gone(stopped, 72*time.Hour, -1), noTTLCheck, false},
		{"stopped, ttl 0", gone(stopped, 72*time.Hour, 0), enabled, false},
		{"stopped, ttl not expired", gone(stopped, time.Hour, 7200), enabled, false},
		{"stopped, ttl expired, no creation date", noDate(gone(stopped, 0, 7200)), enabled, false},
		{"stopped, ttl expired, protected", apiProtected(gone(stopped, 3*time.Hour, 7200)), enabled, false},
		{"stopped, ttl expired, do_not_delete", doNotDelete(gone(stopped, 3*time.Hour, 7200)), enabled, false},
		{"destroy mode, tag match", tagged(gone(stopped, 3*time.Hour, 7200)), destroy, false},
		{"node of the live cluster", newServer(stopped, 3*time.Hour, 7200, []string{wawClusterUUID}, []string{wawClusterShortID}), enabled, false},
		{"live cluster by ClusterId only", newServer(stopped, 3*time.Hour, 7200, []string{ticketClusterUUID}, []string{wawClusterShortID}), enabled, false},
		{"live cluster by kapsule only", newServer(stopped, 3*time.Hour, 7200, []string{wawClusterUUID}, nil), enabled, false},
		{"live cluster in upper case", newServer(stopped, 3*time.Hour, 7200, []string{strings.ToUpper(wawClusterUUID)}, nil), enabled, false},
		{"misshapen kapsule= value", newServer(stopped, 3*time.Hour, 7200, []string{"z7fce20ca"}, nil), enabled, false},
		{"empty kapsule= value", newServer(stopped, 3*time.Hour, 7200, []string{""}, nil), enabled, false},
		{"misshapen ClusterId= value", newServer(stopped, 3*time.Hour, 7200, nil, []string{"qovery"}), enabled, false},
		{"empty ClusterId= value", newServer(stopped, 3*time.Hour, 7200, []string{ticketClusterUUID}, []string{""}), enabled, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			options := tt.options
			reason, got := judgeServer(tt.server, live, &options)
			if got != tt.want {
				t.Errorf("judgeServer() = %t (%s), want %t", got, reason, tt.want)
			}
		})
	}
}
