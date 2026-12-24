package scaleway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/scaleway/scaleway-sdk-go/api/k8s/v1"
	"github.com/scaleway/scaleway-sdk-go/api/lb/v1"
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
