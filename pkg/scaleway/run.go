package scaleway

import (
	"github.com/minio/minio-go/v7"
	"slices"
	"sync"
	"time"

	"github.com/scaleway/scaleway-sdk-go/api/instance/v1"
	"github.com/scaleway/scaleway-sdk-go/api/k8s/v1"
	"github.com/scaleway/scaleway-sdk-go/api/lb/v1"
	"github.com/scaleway/scaleway-sdk-go/api/rdb/v1"
	"github.com/scaleway/scaleway-sdk-go/api/registry/v1"
	"github.com/scaleway/scaleway-sdk-go/api/vpc/v2"
	"github.com/scaleway/scaleway-sdk-go/api/vpcgw/v2"
	"github.com/scaleway/scaleway-sdk-go/scw"
	"github.com/sirupsen/logrus"
)

type ScalewayOptions struct {
	TagValue             string
	TagName              string
	DisableTTLCheck      bool
	IsDestroyingCommand  bool
	DryRun               bool
	Zone                 string     // TODO: use scw.Zone
	Zones                []scw.Zone // the configured zones of Region, for the region passes
	Region               scw.Region
	EnableCluster        bool
	EnableDB             bool
	EnableCR             bool
	EnableBucket         bool
	EnableLB             bool
	EnableLBOrphan       bool
	EnableVolume         bool
	EnableSG             bool
	EnableOrphanIP       bool
	EnableVPC            bool
	EnablePrivateNetwork bool
	EnableServer         bool
	EnableInstanceIP     bool
	EnableGateway        bool
}

type ScalewaySessions struct {
	Cluster      *k8s.API
	Database     *rdb.API
	Namespace    *registry.API
	LoadBalancer *lb.ZonedAPI
	Instance     *instance.API
	Bucket       *minio.Client
	SG           *instance.API
	Network      *vpc.API
	Gateway      *vpcgw.API
}

type funcDeleteExpired func(sessions ScalewaySessions, options ScalewayOptions)

func RunPlecoScaleway(zones []string, interval int64, wg *sync.WaitGroup, options ScalewayOptions) {
	for _, zone := range zones {
		wg.Add(1)
		go runPlecoInZone(zone, interval, wg, options)
	}

	for region, regionZones := range zonesByRegion(zones) {
		wg.Add(1)
		go runPlecoInRegion(region, regionZones, interval, wg, options)
	}
}

func runPlecoInZone(zone string, interval int64, wg *sync.WaitGroup, options ScalewayOptions) {
	defer wg.Done()
	scwZone := scw.Zone(zone)
	sessions := ScalewaySessions{}
	currentSession := CreateSessionWithZone(scwZone)
	options.Zone = scwZone.String()
	options.Region, _ = scwZone.Region()

	logrus.Infof("Starting to check expired resources in zone %s.", zone)

	var listServiceToCheckStatus []funcDeleteExpired

	if options.EnableCluster {
		sessions.Cluster = k8s.NewAPI(currentSession)

		listServiceToCheckStatus = append(listServiceToCheckStatus, DeleteExpiredClusters)
	}

	if options.EnableDB {
		sessions.Database = rdb.NewAPI(currentSession)

		listServiceToCheckStatus = append(listServiceToCheckStatus, DeleteExpiredDatabases)
	}

	if options.EnableVolume {
		sessions.Instance = instance.NewAPI(currentSession)

		listServiceToCheckStatus = append(listServiceToCheckStatus, DeleteExpiredVolumes)
	}

	if options.EnableSG {
		sessions.SG = instance.NewAPI(currentSession)

		listServiceToCheckStatus = append(listServiceToCheckStatus, DeleteDetachedSecurityGroups)
	}

	if options.EnableCR {
		sessions.Namespace = registry.NewAPI(currentSession)
		sessions.Cluster = k8s.NewAPI(currentSession)

		listServiceToCheckStatus = append(listServiceToCheckStatus, DeleteEmptyContainerRegistries)
	}

	if options.EnableOrphanIP {
		if sessions.LoadBalancer == nil {
			sessions.LoadBalancer = lb.NewZonedAPI(currentSession)
		}

		listServiceToCheckStatus = append(listServiceToCheckStatus, DeleteOrphanIPAddresses)
	}

	if options.EnableVPC {
		if sessions.Network == nil {
			sessions.Network = vpc.NewAPI(currentSession)
		}

		listServiceToCheckStatus = append(listServiceToCheckStatus, DeleteExpiredVPCs)
	}

	if options.EnablePrivateNetwork {
		if sessions.Network == nil {
			sessions.Network = vpc.NewAPI(currentSession)
		}

		listServiceToCheckStatus = append(listServiceToCheckStatus, DeleteExpiredPrivateNetworks)
	}

	if options.EnableServer || options.EnableInstanceIP || options.EnableGateway {
		if sessions.Cluster == nil {
			sessions.Cluster = k8s.NewAPI(currentSession)
		}
	}

	if options.EnableServer || options.EnableInstanceIP {
		if sessions.Instance == nil {
			sessions.Instance = instance.NewAPI(currentSession)
		}
	}

	if options.EnableServer {
		listServiceToCheckStatus = append(listServiceToCheckStatus, DeleteStoppedServers)
	}

	if options.EnableInstanceIP {
		listServiceToCheckStatus = append(listServiceToCheckStatus, DeleteDetachedInstanceIPs)
	}

	if options.EnableGateway {
		sessions.Gateway = vpcgw.NewAPI(currentSession)

		listServiceToCheckStatus = append(listServiceToCheckStatus, DeleteOrphanGateways)
	}

	if options.IsDestroyingCommand {
		for _, check := range listServiceToCheckStatus {
			check(sessions, options)
		}
	} else {
		for {
			for _, check := range listServiceToCheckStatus {
				check(sessions, options)
			}

			time.Sleep(time.Duration(interval) * time.Second)
		}
	}
}

func zonesByRegion(zones []string) map[string][]scw.Zone {
	byRegion := make(map[string][]scw.Zone)
	for _, zone := range zones {
		region := GetRegionfromZone(zone)
		if region == "" || slices.Contains(byRegion[region], scw.Zone(zone)) {
			continue
		}
		byRegion[region] = append(byRegion[region], scw.Zone(zone))
	}
	return byRegion
}

func runPlecoInRegion(region string, zones []scw.Zone, interval int64, wg *sync.WaitGroup, options ScalewayOptions) {
	defer wg.Done()
	sessions := ScalewaySessions{}
	options.Region = scw.Region(region)
	options.Zones = zones
	currentSession := CreateSessionWithRegion(options.Region)

	var listServiceToCheckStatus []funcDeleteExpired
	if options.EnableBucket {
		sessions.Bucket = CreateMinIOSession(currentSession)

		listServiceToCheckStatus = append(listServiceToCheckStatus, DeleteExpiredBuckets)
	}

	if options.EnableLB || options.EnableLBOrphan {
		sessions.Cluster = k8s.NewAPI(currentSession)

		if sessions.LoadBalancer == nil {
			sessions.LoadBalancer = lb.NewZonedAPI(currentSession)
		}

		listServiceToCheckStatus = append(listServiceToCheckStatus, DeleteExpiredLBs)
	}

	if options.IsDestroyingCommand {
		for _, check := range listServiceToCheckStatus {
			check(sessions, options)
		}
	} else {
		for {
			for _, check := range listServiceToCheckStatus {
				check(sessions, options)
			}
			time.Sleep(time.Duration(interval) * time.Second)
		}
	}
}
