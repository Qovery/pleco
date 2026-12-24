package scaleway

import (
	"fmt"
	"strings"
	"time"

	"github.com/scaleway/scaleway-sdk-go/api/k8s/v1"
	"github.com/scaleway/scaleway-sdk-go/api/lb/v1"
	"github.com/scaleway/scaleway-sdk-go/scw"
	log "github.com/sirupsen/logrus"

	"github.com/Qovery/pleco/pkg/common"
)

const (
	lbClusterTagPrefix = "cluster="
	lbOrphanGrace      = 24 * time.Hour
)

type ScalewayLB struct {
	common.CloudProviderResource
	Name        string
	Zone        scw.Zone
	ClusterRefs []string
	PublicIps   []string
}

func DeleteExpiredLBs(sessions ScalewaySessions, options ScalewayOptions) {
	candidates, err := getExpiredLBs(sessions.Cluster, sessions.LoadBalancer, &options, time.Now())
	if err != nil {
		log.Errorf("%s; deleting no load balancer in region %s this cycle", err, options.Region)
		return
	}

	count, start := common.ElemToDeleteFormattedInfos("expired load balancer", len(candidates), options.Region.String())

	log.Info(count)

	if options.DryRun || len(candidates) == 0 {
		return
	}

	log.Info(start)

	for _, candidate := range candidates {
		deleteLB(sessions.LoadBalancer, candidate)
	}
}

// getExpiredLBs lists the load balancers of the configured zones first, then takes the cluster
// snapshot, so a cluster created in between is seen as live.
func getExpiredLBs(clusterAPI *k8s.API, lbAPI *lb.ZonedAPI, options *ScalewayOptions, now time.Time) ([]ScalewayLB, error) {
	lbs := []ScalewayLB{}
	seen := make(map[string]bool)
	for _, zone := range options.Zones {
		zoneLBs, err := listLBs(lbAPI, zone, options.TagName)
		if err != nil {
			warnListSkipped("load balancers", "zone "+zone.String(), err)
			continue
		}
		for _, loadBalancer := range zoneLBs {
			if !seen[loadBalancer.Identifier] {
				seen[loadBalancer.Identifier] = true
				lbs = append(lbs, loadBalancer)
			}
		}
	}

	live, err := snapshotLiveClusters(clusterAPI, options.Region, options.TagName)
	if err != nil {
		return nil, err
	}

	candidates := []ScalewayLB{}
	for _, loadBalancer := range lbs {
		reason, isCandidate := judgeLB(loadBalancer, live, options, now)
		if !isCandidate {
			log.Debugf("Keeping load balancer %s (%s) in zone %s: %s", loadBalancer.Identifier, loadBalancer.Name, loadBalancer.Zone, reason)
			continue
		}
		log.Infof("Candidate: type=load_balancer id=%s name=%s zone=%s reason=%q dry_run=%t",
			loadBalancer.Identifier, loadBalancer.Name, loadBalancer.Zone, reason, options.DryRun)
		candidates = append(candidates, loadBalancer)
	}

	return candidates, nil
}

// judgeLB decides on one load balancer. The ttl and destroy rules need EnableLB, the orphan rule
// EnableLBOrphan; a load balancer of a live cluster, or with a cluster= value that isn't a UUID, is always kept.
func judgeLB(loadBalancer ScalewayLB, live liveClusters, options *ScalewayOptions, now time.Time) (string, bool) {
	for _, ref := range loadBalancer.ClusterRefs {
		if !isClusterUUID(ref) {
			return fmt.Sprintf("misshapen cluster= value %q", ref), false
		}
	}
	for _, ref := range loadBalancer.ClusterRefs {
		if live.has(ref) {
			return "linked to live cluster " + ref, false
		}
	}
	if loadBalancer.IsProtected {
		return "do_not_delete", false
	}

	if options.IsDestroyingCommand {
		if options.EnableLB && strings.EqualFold(loadBalancer.Tag, options.TagValue) {
			return "destroy tag match", true
		}
		return "destroy mode, no tag match", false
	}

	if options.EnableLB && loadBalancer.TTL > 0 &&
		common.CheckIfExpired(loadBalancer.CreationDate, loadBalancer.TTL, loadBalancer.Description, false) {
		return "ttl expired", true
	}

	if !options.EnableLBOrphan {
		return "no expired ttl", false
	}
	if len(loadBalancer.ClusterRefs) == 0 {
		return "no expired ttl, no cluster= tag", false
	}
	if loadBalancer.CreationDate.IsZero() {
		return "no creation date", false
	}
	if now.Sub(loadBalancer.CreationDate) < lbOrphanGrace {
		return "cluster gone, within the 24h grace", false
	}
	return "cluster gone", true
}

func getLbClusterRefs(tags []string) []string {
	var refs []string
	for _, tag := range tags {
		if ref, found := strings.CutPrefix(tag, lbClusterTagPrefix); found {
			refs = append(refs, ref)
		}
	}
	return refs
}

func listLBs(lbAPI *lb.ZonedAPI, zone scw.Zone, tagName string) ([]ScalewayLB, error) {
	result, err := lbAPI.ListLBs(&lb.ZonedAPIListLBsRequest{Zone: zone}, scw.WithAllPages())
	if err != nil {
		return nil, err
	}

	loadBalancers := []ScalewayLB{}
	for _, loadBalancer := range result.LBs {
		essentialTags := common.GetEssentialTags(loadBalancer.Tags, tagName)
		var ips []string
		for _, ip := range loadBalancer.IP {
			ips = append(ips, ip.IPAddress)
		}
		lbZone := loadBalancer.Zone
		if lbZone == "" {
			lbZone = zone
		}
		loadBalancers = append(loadBalancers, ScalewayLB{
			CloudProviderResource: common.CloudProviderResource{
				Identifier:   loadBalancer.ID,
				Description:  "Load Balancer: " + loadBalancer.Name,
				CreationDate: timeOrZero(loadBalancer.CreatedAt),
				TTL:          essentialTags.TTL,
				Tag:          essentialTags.Tag,
				IsProtected:  essentialTags.IsProtected,
			},
			Name:        loadBalancer.Name,
			Zone:        lbZone,
			ClusterRefs: getLbClusterRefs(loadBalancer.Tags),
			PublicIps:   ips,
		})
	}

	return loadBalancers, nil
}

func deleteLB(lbAPI *lb.ZonedAPI, loadBalancer ScalewayLB) {
	err := lbAPI.DeleteLB(
		&lb.ZonedAPIDeleteLBRequest{
			LBID:      loadBalancer.Identifier,
			Zone:      loadBalancer.Zone,
			ReleaseIP: true,
		},
	)

	if err != nil {
		log.Errorf("Can't delete load balancer %s in %s: %s", loadBalancer.Name, loadBalancer.Zone, err.Error())
	} else {
		log.Infof("Load balancer %s (%s): %v in %s deleted.", loadBalancer.Name, loadBalancer.Identifier, loadBalancer.PublicIps, loadBalancer.Zone)
	}
}
