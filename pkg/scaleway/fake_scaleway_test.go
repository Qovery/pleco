package scaleway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/scaleway/scaleway-sdk-go/api/instance/v1"
	"github.com/scaleway/scaleway-sdk-go/api/k8s/v1"
	"github.com/scaleway/scaleway-sdk-go/api/lb/v1"
	"github.com/scaleway/scaleway-sdk-go/api/vpcgw/v2"
	"github.com/scaleway/scaleway-sdk-go/scw"
)

// fakeScaleway is an httptest server standing in for the Scaleway API: tests never reach the real one.
type fakeScaleway struct {
	t         *testing.T
	mux       *http.ServeMux
	serverURL string

	mu       sync.Mutex
	requests []string
}

func newFakeScaleway(t *testing.T) *fakeScaleway {
	t.Helper()
	f := &fakeScaleway{t: t, mux: http.NewServeMux()}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.requests = append(f.requests, r.Method+" "+r.URL.Path)
		f.mu.Unlock()
		f.mux.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	f.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request to the fake Scaleway API: %s %s", r.Method, r.URL)
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "not found"})
	})
	// The SDK reads the API's metadata to fill the SRN of listed servers, IPs and volumes.
	f.mux.HandleFunc("GET /metadata", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"platform": "scaleway", "partition": "scw", "domain": "scw.cloud"})
	})
	f.serverURL = server.URL
	return f
}

// client is configured like CreateSessionWithRegion: a default region and no default zone.
func (f *fakeScaleway) client(region scw.Region) *scw.Client {
	f.t.Helper()
	client, err := scw.NewClient(scw.WithAPIURL(f.serverURL), scw.WithDefaultRegion(region))
	if err != nil {
		f.t.Fatalf("can't build the fake client: %s", err)
	}
	return client
}

func (f *fakeScaleway) sessions(region scw.Region) ScalewaySessions {
	client := f.client(region)
	return ScalewaySessions{Cluster: k8s.NewAPI(client), LoadBalancer: lb.NewZonedAPI(client)}
}

func (f *fakeScaleway) handle(pattern string, handler http.HandlerFunc) {
	f.mux.HandleFunc(pattern, handler)
}

func (f *fakeScaleway) seen(request string) bool {
	return f.count(request) > 0
}

func (f *fakeScaleway) count(request string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.requests {
		if r == request {
			n++
		}
	}
	return n
}

func (f *fakeScaleway) all() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.requests...)
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

type fakeCluster struct {
	ID               string
	Name             string
	Tags             []string
	PrivateNetworkID string
}

func (c fakeCluster) json() map[string]any {
	return map[string]any{
		"id":                 c.ID,
		"name":               c.Name,
		"tags":               c.Tags,
		"private_network_id": c.PrivateNetworkID,
		"created_at":         time.Now().Add(-72 * time.Hour).UTC().Format(time.RFC3339),
		"status":             "ready",
	}
}

// clusterPages serves the clusters pageSize at a time, whatever page_size the client asks for.
// totalCount < 0 reports the real number of clusters.
func clusterPages(pageSize int, totalCount int, clusters ...fakeCluster) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		if page < 1 {
			page = 1
		}
		total := totalCount
		if total < 0 {
			total = len(clusters)
		}
		items := []map[string]any{}
		for i := (page - 1) * pageSize; i < page*pageSize && i < len(clusters); i++ {
			items = append(items, clusters[i].json())
		}
		writeJSON(w, http.StatusOK, map[string]any{"total_count": total, "clusters": items})
	}
}

func liveClusterList(clusters ...fakeCluster) http.HandlerFunc {
	return clusterPages(100, -1, clusters...)
}

func failWith(status int, message string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, status, map[string]string{"message": message})
	}
}

type fakeLB struct {
	ID        string
	Name      string
	Tags      []string
	CreatedAt *time.Time
}

func (l fakeLB) json(zone string) map[string]any {
	return map[string]any{
		"id":         l.ID,
		"name":       l.Name,
		"tags":       l.Tags,
		"created_at": l.CreatedAt,
		"zone":       zone,
		"ip":         []map[string]string{{"ip_address": "192.0.2.10"}},
	}
}

func lbList(lbs ...fakeLB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		zone := r.PathValue("zone")
		items := []map[string]any{}
		for _, l := range lbs {
			items = append(items, l.json(zone))
		}
		writeJSON(w, http.StatusOK, map[string]any{"total_count": len(items), "lbs": items})
	}
}

func acceptLBDelete(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("release_ip") != "true" {
			t.Errorf("load balancer %s deleted without release_ip=true", r.PathValue("id"))
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func hoursAgo(h int) *time.Time {
	t := time.Now().Add(-time.Duration(h) * time.Hour).UTC()
	return &t
}

// zoneSessions is configured like CreateSessionWithZone, with the APIs of the zone passes.
func (f *fakeScaleway) zoneSessions(zone scw.Zone) ScalewaySessions {
	f.t.Helper()
	region, err := zone.Region()
	if err != nil {
		f.t.Fatalf("unknown zone %s: %s", zone, err)
	}
	client, err := scw.NewClient(scw.WithAPIURL(f.serverURL), scw.WithDefaultZone(zone), scw.WithDefaultRegion(region))
	if err != nil {
		f.t.Fatalf("can't build the fake client: %s", err)
	}
	return ScalewaySessions{Cluster: k8s.NewAPI(client), Instance: instance.NewAPI(client), Gateway: vpcgw.NewAPI(client)}
}

// index returns the position of the first request equal to request, or -1.
func (f *fakeScaleway) index(request string) int {
	for i, r := range f.all() {
		if r == request {
			return i
		}
	}
	return -1
}

func acceptDelete(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusNoContent)
}

type fakeServer struct {
	ID        string
	Name      string
	State     string
	Type      string
	Tags      []string
	CreatedAt *time.Time
	Protected bool
}

func (s fakeServer) json(zone string) map[string]any {
	return map[string]any{
		"id":              s.ID,
		"name":            s.Name,
		"state":           s.State,
		"commercial_type": s.Type,
		"tags":            s.Tags,
		"creation_date":   s.CreatedAt,
		"protected":       s.Protected,
		"zone":            zone,
	}
}

func serverList(servers ...fakeServer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		zone := r.PathValue("zone")
		items := []map[string]any{}
		for _, s := range servers {
			items = append(items, s.json(zone))
		}
		writeJSON(w, http.StatusOK, map[string]any{"total_count": len(items), "servers": items})
	}
}

type fakeInstanceIP struct {
	ID       string
	Address  string
	ServerID string
	Tags     []string
}

func (ip fakeInstanceIP) json(zone string) map[string]any {
	var server map[string]string
	if ip.ServerID != "" {
		server = map[string]string{"id": ip.ServerID, "name": "node"}
	}
	return map[string]any{"id": ip.ID, "address": ip.Address, "server": server, "tags": ip.Tags, "zone": zone, "type": "routed_ipv4"}
}

func instanceIPList(ips ...fakeInstanceIP) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		zone := r.PathValue("zone")
		items := []map[string]any{}
		for _, ip := range ips {
			items = append(items, ip.json(zone))
		}
		writeJSON(w, http.StatusOK, map[string]any{"total_count": len(items), "ips": items})
	}
}

type fakeGatewayNetwork struct {
	ID               string
	PrivateNetworkID string
}

type fakeGateway struct {
	ID        string
	Name      string
	Tags      []string
	CreatedAt *time.Time
	Networks  []fakeGatewayNetwork
}

func (g fakeGateway) json(zone string) map[string]any {
	networks := []map[string]any{}
	for _, n := range g.Networks {
		networks = append(networks, map[string]any{"id": n.ID, "gateway_id": g.ID, "private_network_id": n.PrivateNetworkID, "zone": zone})
	}
	return map[string]any{
		"id":               g.ID,
		"name":             g.Name,
		"tags":             g.Tags,
		"created_at":       g.CreatedAt,
		"zone":             zone,
		"gateway_networks": networks,
	}
}

// gatewayPages serves the gateways pageSize at a time, and fails the test unless legacy gateways are asked for.
func gatewayPages(t *testing.T, pageSize int, gateways ...fakeGateway) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("include_legacy") != "true" {
			t.Errorf("gateways listed without include_legacy=true: %s", r.URL)
		}
		zone := r.PathValue("zone")
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		if page < 1 {
			page = 1
		}
		items := []map[string]any{}
		for i := (page - 1) * pageSize; i < page*pageSize && i < len(gateways); i++ {
			items = append(items, gateways[i].json(zone))
		}
		writeJSON(w, http.StatusOK, map[string]any{"total_count": len(gateways), "gateways": items})
	}
}

func gatewayList(t *testing.T, gateways ...fakeGateway) http.HandlerFunc {
	return gatewayPages(t, 100, gateways...)
}

func acceptGatewayDelete(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("delete_ip") != "true" {
			t.Errorf("public gateway %s deleted without delete_ip=true", r.PathValue("id"))
		}
		writeJSON(w, http.StatusOK, map[string]any{"id": r.PathValue("id"), "status": "deleting"})
	}
}

func acceptGatewayNetworkDelete(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"id": r.PathValue("id"), "status": "detaching"})
}
