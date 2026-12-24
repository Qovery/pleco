package scaleway

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/scaleway/scaleway-sdk-go/api/k8s/v1"
	"github.com/scaleway/scaleway-sdk-go/scw"
	log "github.com/sirupsen/logrus"
)

var (
	clusterUUIDShape    = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	clusterShortIDShape = regexp.MustCompile(`^z[0-9a-f]{8}$`)
)

// isClusterUUID checks the shape of a Kapsule cluster id, as found in cluster= and kapsule= tags.
func isClusterUUID(value string) bool {
	return clusterUUIDShape.MatchString(strings.ToLower(value))
}

// isClusterShortID checks the shape of a Qovery cluster short id, as found in ClusterId= tags.
func isClusterShortID(value string) bool {
	return clusterShortIDShape.MatchString(strings.ToLower(value))
}

// liveClusters holds the ids of the clusters that exist in a region: their UUIDs and their
// ClusterId short ids. A reference in either set matches, so an extra entry can only spare a resource.
// It also keeps their names and private networks, for the gateway vetoes.
type liveClusters struct {
	ids             map[string]struct{}
	names           []string
	privateNetworks map[string]struct{}
	count           int
}

func newLiveClusters(clusters []ScalewayCluster) liveClusters {
	live := liveClusters{ids: make(map[string]struct{}), privateNetworks: make(map[string]struct{}), count: len(clusters)}
	for _, cluster := range clusters {
		live.ids[strings.ToLower(cluster.Identifier)] = struct{}{}
		if cluster.Name != "" {
			live.names = append(live.names, strings.ToLower(cluster.Name))
		}
		if cluster.PrivateNetworkID != "" {
			live.privateNetworks[strings.ToLower(cluster.PrivateNetworkID)] = struct{}{}
		}
		if cluster.ClusterId == "" {
			continue
		}
		if !isClusterShortID(cluster.ClusterId) {
			log.Debugf("Cluster %s has a misshapen ClusterId tag %q: matching it by UUID only", cluster.Identifier, cluster.ClusterId)
			continue
		}
		live.ids[strings.ToLower(cluster.ClusterId)] = struct{}{}
	}
	return live
}

// has reports whether ref names a live cluster. An empty ref never matches.
func (l liveClusters) has(ref string) bool {
	if ref == "" {
		return false
	}
	_, ok := l.ids[strings.ToLower(ref)]
	return ok
}

// nameContains reports whether a live cluster's name contains id. An empty id never matches.
func (l liveClusters) nameContains(id string) bool {
	if id == "" {
		return false
	}
	for _, name := range l.names {
		if strings.Contains(name, strings.ToLower(id)) {
			return true
		}
	}
	return false
}

// usesPrivateNetwork reports whether a live cluster runs in the private network id. An empty id never matches.
func (l liveClusters) usesPrivateNetwork(id string) bool {
	if id == "" {
		return false
	}
	_, ok := l.privateNetworks[strings.ToLower(id)]
	return ok
}

// clusterRefsVeto keeps a resource whose kapsule= or ClusterId= tags are misshapen or name a live cluster.
func clusterRefsVeto(kapsuleRefs []string, clusterIDRefs []string, live liveClusters) (string, bool) {
	for _, ref := range kapsuleRefs {
		if !isClusterUUID(ref) {
			return fmt.Sprintf("misshapen kapsule= value %q", ref), true
		}
	}
	for _, ref := range clusterIDRefs {
		if !isClusterShortID(ref) {
			return fmt.Sprintf("misshapen ClusterId= value %q", ref), true
		}
	}
	for _, ref := range append(append([]string{}, kapsuleRefs...), clusterIDRefs...) {
		if live.has(ref) {
			return "linked to live cluster " + ref, true
		}
	}
	return "", false
}

// clusterRefsOrNone lists the cluster ids a resource names, for the candidate log line.
func clusterRefsOrNone(kapsuleRefs []string, clusterIDRefs []string) string {
	refs := append(append([]string{}, kapsuleRefs...), clusterIDRefs...)
	if len(refs) == 0 {
		return "none"
	}
	return strings.Join(refs, ",")
}

// tagValues returns the value of every tag that starts with prefix, such as "kapsule=".
func tagValues(tags []string, prefix string) []string {
	var values []string
	for _, tag := range tags {
		if value, found := strings.CutPrefix(tag, prefix); found {
			values = append(values, value)
		}
	}
	return values
}

// snapshotLiveClusters lists the region's clusters now. On error, the caller deletes nothing in the region.
func snapshotLiveClusters(clusterAPI *k8s.API, region scw.Region, tagName string) (liveClusters, error) {
	clusters, err := ListClusters(clusterAPI, region, tagName)
	if err != nil {
		return liveClusters{}, err
	}

	if len(clusters) == 0 {
		log.Warnf("region %s: 0 live clusters", region)
	} else {
		log.Infof("region %s: %d live clusters", region, len(clusters))
	}

	return newLiveClusters(clusters), nil
}

// listErrorReason says why a list call failed, naming a product Scaleway doesn't serve in that location.
func listErrorReason(err error) string {
	var responseErr *scw.ResponseError
	if errors.As(err, &responseErr) && responseErr.StatusCode == http.StatusNotImplemented {
		return "not served there (HTTP 501): " + err.Error()
	}
	return err.Error()
}

func warnListSkipped(product string, location string, err error) {
	log.Warnf("Can't list %s in %s, skipping it this cycle: %s", product, location, listErrorReason(err))
}

func timeOrZero(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return t.UTC()
}
