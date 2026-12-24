package scaleway

import (
	"time"

	"github.com/scaleway/scaleway-sdk-go/api/instance/v1"
	"github.com/scaleway/scaleway-sdk-go/scw"
	log "github.com/sirupsen/logrus"

	"github.com/Qovery/pleco/pkg/common"
)

const (
	kapsuleTagPrefix   = "kapsule="
	clusterIDTagPrefix = "ClusterId="
)

type ScalewayServer struct {
	common.CloudProviderResource
	Name           string
	Zone           scw.Zone
	State          instance.ServerState
	CommercialType string
	APIProtected   bool
	KapsuleRefs    []string
	ClusterIDRefs  []string
}

func DeleteStoppedServers(sessions ScalewaySessions, options ScalewayOptions) {
	zone := scw.Zone(options.Zone)
	servers, err := listServers(sessions.Instance, zone, options.TagName)
	if err != nil {
		warnListSkipped("servers", "zone "+options.Zone, err)
		return
	}

	live, err := snapshotLiveClusters(sessions.Cluster, options.Region, options.TagName)
	if err != nil {
		log.Errorf("%s; deleting no server in zone %s this cycle", err, options.Zone)
		return
	}

	candidates := []ScalewayServer{}
	for _, server := range servers {
		reason, isCandidate := judgeServer(server, live, &options)
		if !isCandidate {
			log.Debugf("Keeping server %s (%s) in zone %s: %s", server.Identifier, server.Name, server.Zone, reason)
			continue
		}
		log.Infof("Candidate: type=server id=%s name=%s zone=%s reason=%q dry_run=%t cluster=%s live_clusters=%d",
			server.Identifier, server.Name, server.Zone, reason, options.DryRun,
			clusterRefsOrNone(server.KapsuleRefs, server.ClusterIDRefs), live.count)
		candidates = append(candidates, server)
	}

	count, start := common.ElemToDeleteFormattedInfos("stopped expired server", len(candidates), options.Zone, true)

	log.Info(count)

	if options.DryRun || len(candidates) == 0 {
		return
	}

	log.Info(start)

	for _, candidate := range candidates {
		deleteServer(sessions.Instance, candidate)
	}
}

// judgeServer decides on one server: stopped, an explicit ttl that expired, and no live or misshapen cluster tag.
func judgeServer(server ScalewayServer, live liveClusters, options *ScalewayOptions) (string, bool) {
	if options.IsDestroyingCommand {
		return "destroy mode", false
	}
	if server.State != instance.ServerStateStopped {
		return "state " + string(server.State), false
	}
	if server.APIProtected {
		return "protected", false
	}
	if server.IsProtected {
		return "do_not_delete", false
	}
	if server.TTL <= 0 {
		return "no explicit ttl", false
	}
	if server.CreationDate.IsZero() {
		return "no creation date", false
	}
	if !common.CheckIfExpired(server.CreationDate, server.TTL, server.Description, false) {
		return "ttl not expired", false
	}
	if reason, vetoed := clusterRefsVeto(server.KapsuleRefs, server.ClusterIDRefs, live); vetoed {
		return reason, false
	}
	if len(server.KapsuleRefs) == 0 && len(server.ClusterIDRefs) == 0 {
		return "stopped, ttl expired, no cluster tag", true
	}
	return "stopped, ttl expired, cluster gone", true
}

func listServers(instanceAPI *instance.API, zone scw.Zone, tagName string) ([]ScalewayServer, error) {
	result, err := instanceAPI.ListServers(&instance.ListServersRequest{Zone: zone}, scw.WithAllPages())
	if err != nil {
		return nil, err
	}

	servers := []ScalewayServer{}
	for _, server := range result.Servers {
		essentialTags := common.GetEssentialTags(server.Tags, tagName)
		serverZone := server.Zone
		if serverZone == "" {
			serverZone = zone
		}
		servers = append(servers, ScalewayServer{
			CloudProviderResource: common.CloudProviderResource{
				Identifier:   server.ID,
				Description:  "Server: " + server.Name,
				CreationDate: laterOf(essentialTags.CreationDate, timeOrZero(server.CreationDate)),
				TTL:          essentialTags.TTL,
				Tag:          essentialTags.Tag,
				IsProtected:  essentialTags.IsProtected,
			},
			Name:           server.Name,
			Zone:           serverZone,
			State:          server.State,
			CommercialType: server.CommercialType,
			APIProtected:   server.Protected,
			KapsuleRefs:    tagValues(server.Tags, kapsuleTagPrefix),
			ClusterIDRefs:  tagValues(server.Tags, clusterIDTagPrefix),
		})
	}

	return servers, nil
}

func deleteServer(instanceAPI *instance.API, server ScalewayServer) {
	err := instanceAPI.DeleteServer(&instance.DeleteServerRequest{Zone: server.Zone, ServerID: server.Identifier})
	if err != nil {
		log.Errorf("Can't delete server %s (%s) in %s: %s", server.Name, server.Identifier, server.Zone, err.Error())
	} else {
		log.Infof("Server %s (%s, %s) in %s deleted.", server.Name, server.Identifier, server.CommercialType, server.Zone)
	}
}

func laterOf(a time.Time, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
