package scaleway

import (
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/scaleway/scaleway-sdk-go/api/k8s/v1"
	"github.com/scaleway/scaleway-sdk-go/scw"

	"github.com/Qovery/pleco/pkg/common"
)

func TestListClustersKeepsWhatThePassesNeed(t *testing.T) {
	fake := newFakeScaleway(t)
	fake.handle("GET /k8s/v1/regions/fr-par/clusters", liveClusterList(fakeCluster{
		ID: liveClusterUUID, Name: "qovery-z11aa22bb", Tags: []string{"ClusterId=z11aa22bb"}, PrivateNetworkID: "pn-1",
	}))

	clusters, err := ListClusters(k8s.NewAPI(fake.client(scw.RegionNlAms)), scw.RegionFrPar, "")

	if err != nil {
		t.Fatalf("ListClusters() error = %s", err)
	}
	if len(clusters) != 1 {
		t.Fatalf("ListClusters() = %v, want one cluster", clusters)
	}
	got := clusters[0]
	if got.Identifier != liveClusterUUID || got.Name != "qovery-z11aa22bb" || got.ClusterId != "z11aa22bb" || got.PrivateNetworkID != "pn-1" {
		t.Errorf("ListClusters() = %+v, want id, name, ClusterId tag and private network kept", got)
	}
	if got.CreationDate.IsZero() {
		t.Error("creation date lost")
	}
}

func TestLiveClusters(t *testing.T) {
	live := newLiveClusters([]ScalewayCluster{
		{CloudProviderResource: common.CloudProviderResource{Identifier: liveClusterUUID}, ClusterId: "z11aa22bb"},
		{CloudProviderResource: common.CloudProviderResource{Identifier: "0b6a9f42-1c3d-4e5f-8a7b-9c0d1e2f3a4b"}, ClusterId: "not-a-short-id"},
	})

	tests := []struct {
		ref  string
		want bool
	}{
		{liveClusterUUID, true},
		{strings.ToUpper(liveClusterUUID), true},
		{"z11aa22bb", true},
		{"0b6a9f42-1c3d-4e5f-8a7b-9c0d1e2f3a4b", true},
		{"not-a-short-id", false},
		{goneClusterUUID, false},
		{"", false},
	}
	for _, tt := range tests {
		if got := live.has(tt.ref); got != tt.want {
			t.Errorf("has(%q) = %t, want %t", tt.ref, got, tt.want)
		}
	}
	if live.count != 2 {
		t.Errorf("count = %d, want 2", live.count)
	}
}

func TestClusterIDShapes(t *testing.T) {
	for value, want := range map[string]bool{
		liveClusterUUID:                         true,
		strings.ToUpper(liveClusterUUID):        true,
		"6f1c2a7e4b1d4c8e9a510d2b7c3e8f10":      false,
		"6f1c2a7e-4b1d-4c8e-9a51-0d2b7c3e8f1":   false,
		"6f1c2a7e-4b1d-4c8e-9a51-0d2b7c3e8f10x": false,
		"z11aa22bb":                             false,
		"":                                      false,
	} {
		if got := isClusterUUID(value); got != want {
			t.Errorf("isClusterUUID(%q) = %t, want %t", value, got, want)
		}
	}
	for value, want := range map[string]bool{
		"z11aa22bb":  true,
		"z11aa22b":   false,
		"z11aa22bbc": false,
		"a11aa22bb":  false,
		"z11aa22bg":  false,
		"":           false,
	} {
		if got := isClusterShortID(value); got != want {
			t.Errorf("isClusterShortID(%q) = %t, want %t", value, got, want)
		}
	}
}

func TestListErrorReason(t *testing.T) {
	notServed := &scw.ResponseError{StatusCode: http.StatusNotImplemented, Message: "unknown service"}
	if got := listErrorReason(notServed); !strings.Contains(got, "HTTP 501") {
		t.Errorf("listErrorReason(501) = %q, want it to say HTTP 501", got)
	}
	other := &scw.ResponseError{StatusCode: http.StatusForbidden, Message: "denied"}
	if got := listErrorReason(other); strings.Contains(got, "501") || got != other.Error() {
		t.Errorf("listErrorReason(403) = %q, want the error itself", got)
	}
	if got := listErrorReason(errors.New("timeout")); got != "timeout" {
		t.Errorf("listErrorReason(timeout) = %q", got)
	}
}

func TestZonesByRegion(t *testing.T) {
	got := zonesByRegion([]string{"fr-par-1", "nl-ams-1", "fr-par-2", "fr-par-1"})
	want := map[string][]scw.Zone{
		"fr-par": {scw.ZoneFrPar1, scw.ZoneFrPar2},
		"nl-ams": {scw.ZoneNlAms1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("zonesByRegion() = %v, want %v: only the configured zones, once each", got, want)
	}
}

func TestClusterRefsOrNone(t *testing.T) {
	if got := clusterRefsOrNone(nil, nil); got != "none" {
		t.Errorf("clusterRefsOrNone() = %q, want none", got)
	}
	if got := clusterRefsOrNone([]string{goneClusterUUID}, []string{"z7fce20ca"}); got != goneClusterUUID+",z7fce20ca" {
		t.Errorf("clusterRefsOrNone() = %q", got)
	}
}
