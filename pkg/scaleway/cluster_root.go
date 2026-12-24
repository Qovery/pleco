package scaleway

import (
	"fmt"

	"github.com/scaleway/scaleway-sdk-go/api/k8s/v1"
	"github.com/scaleway/scaleway-sdk-go/scw"
	log "github.com/sirupsen/logrus"

	"github.com/Qovery/pleco/pkg/common"
)

type ScalewayCluster struct {
	common.CloudProviderResource
	Name             string
	ClusterId        string
	PrivateNetworkID string
}

func DeleteExpiredClusters(sessions ScalewaySessions, options ScalewayOptions) {
	expiredClusters, err := getExpiredClusters(sessions.Cluster, &options)
	if err != nil {
		log.Errorf("%s; deleting no cluster in region %s this cycle", err, options.Region)
		return
	}

	count, start := common.ElemToDeleteFormattedInfos("expired cluster", len(expiredClusters), options.Zone, true)

	log.Info(count)

	if options.DryRun || len(expiredClusters) == 0 {
		return
	}

	log.Info(start)

	for _, expiredCluster := range expiredClusters {
		deleteCluster(sessions.Cluster, expiredCluster, options.Zone)
	}
}

const clusterPageSize uint32 = 100

// ListClusters returns every cluster of the region, or an error: never a short list.
// It reads the pages itself because scw.WithAllPages replaces TotalCount with the number of
// clusters read and stops silently on an empty page, which hides an incomplete list.
func ListClusters(clusterAPI *k8s.API, region scw.Region, tagName string) ([]ScalewayCluster, error) {
	clusters := []ScalewayCluster{}
	pageSize := clusterPageSize
	for page := int32(1); ; page++ {
		result, err := clusterAPI.ListClusters(&k8s.ListClustersRequest{Region: region, Page: &page, PageSize: &pageSize})
		if err != nil {
			return nil, fmt.Errorf("can't list clusters in region %s (page %d): %w", region, page, err)
		}

		for _, cluster := range result.Clusters {
			if cluster.ID == "" {
				return nil, fmt.Errorf("incomplete cluster list in region %s: a cluster named %q has no id", region, cluster.Name)
			}
			clusters = append(clusters, toScalewayCluster(cluster, tagName))
		}

		if uint64(len(clusters)) >= result.TotalCount {
			return clusters, nil
		}
		if len(result.Clusters) == 0 {
			return nil, fmt.Errorf("incomplete cluster list in region %s: read %d of %d clusters", region, len(clusters), result.TotalCount)
		}
	}
}

func toScalewayCluster(cluster *k8s.Cluster, tagName string) ScalewayCluster {
	essentialTags := common.GetEssentialTags(cluster.Tags, tagName)
	privateNetworkID := ""
	if cluster.PrivateNetworkID != nil {
		privateNetworkID = *cluster.PrivateNetworkID
	}

	return ScalewayCluster{
		CloudProviderResource: common.CloudProviderResource{
			Identifier:   cluster.ID,
			Description:  "Cluster: " + cluster.Name,
			CreationDate: timeOrZero(cluster.CreatedAt),
			TTL:          essentialTags.TTL,
			Tag:          essentialTags.Tag,
			IsProtected:  essentialTags.IsProtected,
		},
		Name:             cluster.Name,
		ClusterId:        essentialTags.ClusterId,
		PrivateNetworkID: privateNetworkID,
	}
}

func getExpiredClusters(clusterAPI *k8s.API, options *ScalewayOptions) ([]ScalewayCluster, error) {
	clusters, err := ListClusters(clusterAPI, options.Region, options.TagName)
	if err != nil {
		return nil, err
	}

	expiredClusters := []ScalewayCluster{}
	for _, cluster := range clusters {
		if cluster.CreationDate.IsZero() {
			log.Debugf("Keeping cluster %s (%s): no creation date", cluster.Name, cluster.Identifier)
			continue
		}
		if cluster.IsResourceExpired(options.TagValue, options.DisableTTLCheck) {
			expiredClusters = append(expiredClusters, cluster)
		}
	}

	return expiredClusters, nil
}

func deleteCluster(clusterAPI *k8s.API, cluster ScalewayCluster, region string) {
	_, err := clusterAPI.DeleteCluster(
		&k8s.DeleteClusterRequest{
			ClusterID:               cluster.Identifier,
			WithAdditionalResources: true,
		})

	if err != nil {
		log.Errorf("Can't delete cluster %s: %s", cluster.Name, err.Error())
	} else {
		log.Debugf("Kapsule cluster %s in %s deleted.", cluster.Name, region)
	}
}
