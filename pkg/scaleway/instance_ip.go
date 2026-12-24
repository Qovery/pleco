package scaleway

import (
	"github.com/scaleway/scaleway-sdk-go/api/instance/v1"
	"github.com/scaleway/scaleway-sdk-go/scw"
	log "github.com/sirupsen/logrus"

	"github.com/Qovery/pleco/pkg/common"
)

type ScalewayInstanceIP struct {
	ID            string
	Address       string
	Zone          scw.Zone
	Attached      bool
	ServerID      string
	IsProtected   bool
	KapsuleRefs   []string
	ClusterIDRefs []string
}

func DeleteDetachedInstanceIPs(sessions ScalewaySessions, options ScalewayOptions) {
	zone := scw.Zone(options.Zone)
	ips, err := listInstanceIPs(sessions.Instance, zone, options.TagName)
	if err != nil {
		warnListSkipped("instance IPs", "zone "+options.Zone, err)
		return
	}

	live, err := snapshotLiveClusters(sessions.Cluster, options.Region, options.TagName)
	if err != nil {
		log.Errorf("%s; releasing no instance IP in zone %s this cycle", err, options.Zone)
		return
	}

	candidates := []ScalewayInstanceIP{}
	for _, ip := range ips {
		reason, isCandidate := judgeInstanceIP(ip, live, &options)
		if !isCandidate {
			log.Debugf("Keeping instance IP %s (%s) in zone %s: %s", ip.ID, ip.Address, ip.Zone, reason)
			continue
		}
		log.Infof("Candidate: type=instance_ip id=%s name=%s zone=%s reason=%q dry_run=%t cluster=%s live_clusters=%d",
			ip.ID, ip.Address, ip.Zone, reason, options.DryRun,
			clusterRefsOrNone(ip.KapsuleRefs, ip.ClusterIDRefs), live.count)
		candidates = append(candidates, ip)
	}

	count, start := common.ElemToDeleteFormattedInfos("detached instance IP", len(candidates), options.Zone, true)

	log.Info(count)

	if options.DryRun || len(candidates) == 0 {
		return
	}

	log.Info(start)

	for _, candidate := range candidates {
		deleteInstanceIP(sessions.Instance, candidate)
	}
}

// judgeInstanceIP decides on one flexible IP: detached, and its kapsule= cluster is gone. An instance IP
// has no creation date, so there is no grace period; a kapsule= IP can't exist before its cluster.
func judgeInstanceIP(ip ScalewayInstanceIP, live liveClusters, options *ScalewayOptions) (string, bool) {
	if options.IsDestroyingCommand {
		return "destroy mode", false
	}
	if ip.Attached {
		return "attached to server " + ip.ServerID, false
	}
	if ip.IsProtected {
		return "do_not_delete", false
	}
	if len(ip.KapsuleRefs) == 0 {
		return "no kapsule= tag", false
	}
	if reason, vetoed := clusterRefsVeto(ip.KapsuleRefs, ip.ClusterIDRefs, live); vetoed {
		return reason, false
	}
	return "detached, cluster gone", true
}

func listInstanceIPs(instanceAPI *instance.API, zone scw.Zone, tagName string) ([]ScalewayInstanceIP, error) {
	result, err := instanceAPI.ListIPs(&instance.ListIPsRequest{Zone: zone}, scw.WithAllPages())
	if err != nil {
		return nil, err
	}

	ips := []ScalewayInstanceIP{}
	for _, ip := range result.IPs {
		ipZone := ip.Zone
		if ipZone == "" {
			ipZone = zone
		}
		serverID := ""
		if ip.Server != nil {
			serverID = ip.Server.ID
		}
		ips = append(ips, ScalewayInstanceIP{
			ID:            ip.ID,
			Address:       ip.Address.String(),
			Zone:          ipZone,
			Attached:      ip.Server != nil,
			ServerID:      serverID,
			IsProtected:   common.GetEssentialTags(ip.Tags, tagName).IsProtected,
			KapsuleRefs:   tagValues(ip.Tags, kapsuleTagPrefix),
			ClusterIDRefs: tagValues(ip.Tags, clusterIDTagPrefix),
		})
	}

	return ips, nil
}

func deleteInstanceIP(instanceAPI *instance.API, ip ScalewayInstanceIP) {
	err := instanceAPI.DeleteIP(&instance.DeleteIPRequest{Zone: ip.Zone, IP: ip.ID})
	if err != nil {
		log.Errorf("Can't release instance IP %s (%s) in %s: %s", ip.Address, ip.ID, ip.Zone, err.Error())
	} else {
		log.Infof("Instance IP %s (%s) in %s released.", ip.Address, ip.ID, ip.Zone)
	}
}
