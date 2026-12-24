package scaleway

import (
	"strings"
	"time"

	"github.com/scaleway/scaleway-sdk-go/api/vpcgw/v2"
	"github.com/scaleway/scaleway-sdk-go/scw"
	log "github.com/sirupsen/logrus"

	"github.com/Qovery/pleco/pkg/common"
)

const (
	gatewayNamePrefix  = "pgw_"
	gatewayOrphanGrace = 24 * time.Hour
)

type ScalewayGatewayNetwork struct {
	ID               string
	PrivateNetworkID string
}

type ScalewayGateway struct {
	common.CloudProviderResource
	Name            string
	Zone            scw.Zone
	ClusterIDRefs   []string
	GatewayNetworks []ScalewayGatewayNetwork
}

func DeleteOrphanGateways(sessions ScalewaySessions, options ScalewayOptions) {
	zone := scw.Zone(options.Zone)
	gateways, err := listGateways(sessions.Gateway, zone, options.TagName)
	if err != nil {
		warnListSkipped("public gateways", "zone "+options.Zone, err)
		return
	}

	live, err := snapshotLiveClusters(sessions.Cluster, options.Region, options.TagName)
	if err != nil {
		log.Errorf("%s; deleting no public gateway in zone %s this cycle", err, options.Zone)
		return
	}

	candidates := []ScalewayGateway{}
	for _, gateway := range gateways {
		reason, isCandidate := judgeGateway(gateway, live, &options, time.Now())
		if !isCandidate {
			log.Debugf("Keeping public gateway %s (%s) in zone %s: %s", gateway.Identifier, gateway.Name, gateway.Zone, reason)
			continue
		}
		log.Infof("Candidate: type=gateway id=%s name=%s zone=%s reason=%q dry_run=%t cluster=%s live_clusters=%d",
			gateway.Identifier, gateway.Name, gateway.Zone, reason, options.DryRun,
			clusterRefsOrNone(nil, gateway.ClusterIDRefs), live.count)
		candidates = append(candidates, gateway)
	}

	count, start := common.ElemToDeleteFormattedInfos("orphan public gateway", len(candidates), options.Zone, true)

	log.Info(count)

	if options.DryRun || len(candidates) == 0 {
		return
	}

	log.Info(start)

	for _, candidate := range candidates {
		deleteGateway(sessions.Gateway, candidate)
	}
}

// judgeGateway decides on one public gateway made by the engine for a cluster (pgw_<ClusterId>).
// A live cluster keeps it by ClusterId, by a name that contains the id, or by its private network.
func judgeGateway(gateway ScalewayGateway, live liveClusters, options *ScalewayOptions, now time.Time) (string, bool) {
	if options.IsDestroyingCommand {
		return "destroy mode", false
	}
	clusterID, found := strings.CutPrefix(gateway.Name, gatewayNamePrefix)
	if !found {
		return "name without the pgw_ prefix", false
	}
	if !isClusterShortID(clusterID) {
		return "misshapen cluster id in the name " + gateway.Name, false
	}
	if len(gateway.ClusterIDRefs) == 0 {
		return "no ClusterId= tag", false
	}
	for _, ref := range gateway.ClusterIDRefs {
		if ref != clusterID {
			return "ClusterId= tag " + ref + " doesn't match the name", false
		}
	}
	if gateway.IsProtected {
		return "do_not_delete", false
	}
	if live.has(clusterID) {
		return "linked to live cluster " + clusterID, false
	}
	if live.nameContains(clusterID) {
		return "a live cluster's name contains " + clusterID, false
	}
	for _, network := range gateway.GatewayNetworks {
		if live.usesPrivateNetwork(network.PrivateNetworkID) {
			return "attached to private network " + network.PrivateNetworkID + " of a live cluster", false
		}
	}
	if gateway.CreationDate.IsZero() {
		return "no creation date", false
	}
	if now.Sub(gateway.CreationDate) < gatewayOrphanGrace {
		return "cluster gone, within the 24h grace", false
	}
	return "cluster gone", true
}

func listGateways(gatewayAPI *vpcgw.API, zone scw.Zone, tagName string) ([]ScalewayGateway, error) {
	includeLegacy := true
	result, err := gatewayAPI.ListGateways(&vpcgw.ListGatewaysRequest{Zone: zone, IncludeLegacy: &includeLegacy}, scw.WithAllPages())
	if err != nil {
		return nil, err
	}

	gateways := []ScalewayGateway{}
	for _, gateway := range result.Gateways {
		essentialTags := common.GetEssentialTags(gateway.Tags, tagName)
		gatewayZone := gateway.Zone
		if gatewayZone == "" {
			gatewayZone = zone
		}
		networks := []ScalewayGatewayNetwork{}
		for _, network := range gateway.GatewayNetworks {
			networks = append(networks, ScalewayGatewayNetwork{ID: network.ID, PrivateNetworkID: network.PrivateNetworkID})
		}
		gateways = append(gateways, ScalewayGateway{
			CloudProviderResource: common.CloudProviderResource{
				Identifier:   gateway.ID,
				Description:  "Public gateway: " + gateway.Name,
				CreationDate: timeOrZero(gateway.CreatedAt),
				TTL:          essentialTags.TTL,
				Tag:          essentialTags.Tag,
				IsProtected:  essentialTags.IsProtected,
			},
			Name:            gateway.Name,
			Zone:            gatewayZone,
			ClusterIDRefs:   tagValues(gateway.Tags, clusterIDTagPrefix),
			GatewayNetworks: networks,
		})
	}

	return gateways, nil
}

// deleteGateway detaches every gateway network, then deletes the gateway with its public IP. It stops
// at the first error; the next cycle lists the gateway again and retries.
func deleteGateway(gatewayAPI *vpcgw.API, gateway ScalewayGateway) {
	for _, network := range gateway.GatewayNetworks {
		_, err := gatewayAPI.DeleteGatewayNetwork(&vpcgw.DeleteGatewayNetworkRequest{Zone: gateway.Zone, GatewayNetworkID: network.ID})
		if err != nil {
			log.Errorf("Can't delete gateway network %s of public gateway %s in %s, retrying next cycle: %s", network.ID, gateway.Name, gateway.Zone, err.Error())
			return
		}
		log.Infof("Gateway network %s of public gateway %s in %s deleted.", network.ID, gateway.Name, gateway.Zone)
	}

	_, err := gatewayAPI.DeleteGateway(&vpcgw.DeleteGatewayRequest{Zone: gateway.Zone, GatewayID: gateway.Identifier, DeleteIP: true})
	if err != nil {
		log.Errorf("Can't delete public gateway %s (%s) in %s, retrying next cycle: %s", gateway.Name, gateway.Identifier, gateway.Zone, err.Error())
		return
	}
	log.Infof("Public gateway %s (%s) and its IP in %s deleted.", gateway.Name, gateway.Identifier, gateway.Zone)
}
