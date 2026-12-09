package spacequota

import (
	"context"
	"testing"

	"github.com/SAP/crossplane-provider-cloudfoundry/apis/resources/v1alpha1"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/guidname"

	"github.com/SAP/xp-clifford/mkcontainer"
	"github.com/SAP/xp-clifford/yaml"
	"github.com/cloudfoundry/go-cfclient/v3/resource"
	cpresource "github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"k8s.io/utils/ptr"
)

// mockEventHandler is a test double for export.EventHandler
type mockEventHandler struct {
	warnings  []error
	resources []cpresource.Object
}

func (m *mockEventHandler) Warn(err error) {
	m.warnings = append(m.warnings, err)
}

func (m *mockEventHandler) Resource(r cpresource.Object) {
	m.resources = append(m.resources, r)
}

func (m *mockEventHandler) Stop() {}

// testSpace is a minimal container item standing in for an exported space.
type testSpace struct {
	guid string
	name string
}

func (s *testSpace) GetGUID() string { return s.guid }
func (s *testSpace) GetName() string { return s.name }

func createTestSpaceQuota(name, guid, orgGUID string, spaceGUIDs ...string) *res {
	sq := &resource.SpaceQuota{
		Name: name,
		Resource: resource.Resource{
			GUID: guid,
		},
	}
	if orgGUID != "" {
		sq.Relationships.Organization = &resource.ToOneRelationship{
			Data: &resource.Relationship{GUID: orgGUID},
		}
	}
	if spaceGUIDs != nil {
		data := make([]resource.Relationship, len(spaceGUIDs))
		for i, g := range spaceGUIDs {
			data[i] = resource.Relationship{GUID: g}
		}
		sq.Relationships.Spaces = &resource.ToManyRelationships{Data: data}
	}
	return &res{
		SpaceQuota:          sq,
		ResourceWithComment: yaml.NewResourceWithComment(nil),
	}
}

func floatEqual(t *testing.T, field string, got *float64, want *int) {
	t.Helper()
	if want == nil {
		if got != nil {
			t.Errorf("expected %s to be nil, got %v", field, *got)
		}
		return
	}
	if got == nil || *got != float64(*want) {
		t.Errorf("expected %s to be %d, got %v", field, *want, got)
	}
}

func TestMatchesSpaces(t *testing.T) {
	tests := []struct {
		name       string
		sq         *res
		spaceGuids []string
		want       bool
	}{
		{
			name: "unassigned quota without spaces relationship",
			sq:   createTestSpaceQuota("quota", "sq-guid", "org-guid"),
			want: true,
		},
		{
			name: "unassigned quota with empty spaces",
			sq:   createTestSpaceQuota("quota", "sq-guid", "org-guid", []string{}...),
			want: true,
		},
		{
			name:       "assigned to selected space",
			sq:         createTestSpaceQuota("quota", "sq-guid", "org-guid", "space-a", "space-b"),
			spaceGuids: []string{"space-b"},
			want:       true,
		},
		{
			name:       "assigned only to other spaces",
			sq:         createTestSpaceQuota("quota", "sq-guid", "org-guid", "space-c"),
			spaceGuids: []string{"space-a", "space-b"},
			want:       false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := matchesSpaces(tt.sq.SpaceQuota, tt.spaceGuids); got != tt.want {
				t.Errorf("matchesSpaces() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestFilter(t *testing.T) {
	quota := createTestSpaceQuota("testSpaceQuota", "sq-guid", "org-guid").SpaceQuota
	other := createTestSpaceQuota("other", "other-guid", "org-guid", "space-c").SpaceQuota
	// What the interactive picker shows for the quota.
	picked := guidname.NewName(&res{SpaceQuota: quota, ResourceWithComment: yaml.NewResourceWithComment(nil)}).String()

	tests := []struct {
		name     string
		selected []string
		want     []string
	}{
		{name: "no filter keeps quotas of selected spaces and unassigned ones", want: []string{"sq-guid"}},
		{name: "interactively picked value matches by GUID", selected: []string{picked}, want: []string{"sq-guid"}},
		{name: "regex matches CF name", selected: []string{"test.*"}, want: []string{"sq-guid"}},
		{name: "quota of an unselected space is skipped", selected: []string{"^other$"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, err := newMatcher(tt.selected)
			if err != nil {
				t.Fatal(err)
			}
			got := filter([]*resource.SpaceQuota{quota, other}, []string{"space-a"}, m)
			if len(got) != len(tt.want) {
				t.Fatalf("expected %d space quotas, got %d", len(tt.want), len(got))
			}
			for i, want := range tt.want {
				if got[i].GetGUID() != want {
					t.Errorf("expected space quota %s, got %s", want, got[i].GetGUID())
				}
			}
		})
	}
}

func TestNewMatcherInvalidRegex(t *testing.T) {
	if _, err := newMatcher([]string{"("}); err == nil {
		t.Error("expected error for invalid regex")
	}
}

func TestIntToFloat(t *testing.T) {
	if got := intToFloat(nil); got != nil {
		t.Errorf("expected nil, got %v", *got)
	}
	if got := intToFloat(ptr.To(0)); got == nil || *got != 0 {
		t.Errorf("expected 0, got %v", got)
	}
	if got := intToFloat(ptr.To(1024)); got == nil || *got != 1024 {
		t.Errorf("expected 1024, got %v", got)
	}
}

func TestConvertSpaceQuota(t *testing.T) {
	tests := []struct {
		name  string
		sq    *res
		check func(t *testing.T, sq *res, got *v1alpha1.SpaceQuota)
	}{
		{
			name: "metadata and management policies",
			sq:   createTestSpaceQuota("My_Quota", "sq-guid", "org-guid"),
			check: func(t *testing.T, _ *res, got *v1alpha1.SpaceQuota) {
				if got.Kind != v1alpha1.SpaceQuota_Kind {
					t.Errorf("expected kind %s, got %s", v1alpha1.SpaceQuota_Kind, got.Kind)
				}
				if got.APIVersion != v1alpha1.CRDGroupVersion.String() {
					t.Errorf("expected apiVersion %s, got %s", v1alpha1.CRDGroupVersion.String(), got.APIVersion)
				}
				if got.Name != "my-quota" {
					t.Errorf("expected sanitized name 'my-quota', got %s", got.Name)
				}
				if v := got.Annotations["crossplane.io/external-name"]; v != "sq-guid" {
					t.Errorf("expected external-name 'sq-guid', got %s", v)
				}
				if len(got.Spec.ManagementPolicies) != 1 || got.Spec.ManagementPolicies[0] != xpv2.ManagementActionObserve {
					t.Errorf("expected management policies [Observe], got %v", got.Spec.ManagementPolicies)
				}
				if got.Spec.ForProvider.Name == nil || *got.Spec.ForProvider.Name != "My_Quota" {
					t.Errorf("expected forProvider.name 'My_Quota', got %v", got.Spec.ForProvider.Name)
				}
				if got.Spec.ForProvider.Org == nil || *got.Spec.ForProvider.Org != "org-guid" {
					t.Errorf("expected org 'org-guid', got %v", got.Spec.ForProvider.Org)
				}
			},
		},
		{
			name: "all quota limits set",
			sq: func() *res {
				sq := createTestSpaceQuota("quota", "sq-guid", "org-guid")
				sq.Apps = resource.AppsQuota{
					TotalMemoryInMB:              ptr.To(10240),
					PerProcessMemoryInMB:         ptr.To(2048),
					LogRateLimitInBytesPerSecond: ptr.To(1000),
					TotalInstances:               ptr.To(25),
					PerAppTasks:                  ptr.To(5),
				}
				sq.Services = resource.ServicesQuota{
					PaidServicesAllowed:   true,
					TotalServiceInstances: ptr.To(10),
					TotalServiceKeys:      ptr.To(20),
				}
				sq.Routes = resource.RoutesQuota{
					TotalRoutes:        ptr.To(30),
					TotalReservedPorts: ptr.To(4),
				}
				return sq
			}(),
			check: func(t *testing.T, sq *res, got *v1alpha1.SpaceQuota) {
				fp := got.Spec.ForProvider
				if fp.AllowPaidServicePlans == nil || !*fp.AllowPaidServicePlans {
					t.Errorf("expected allowPaidServicePlans true, got %v", fp.AllowPaidServicePlans)
				}
				floatEqual(t, "totalMemory", fp.TotalMemory, sq.Apps.TotalMemoryInMB)
				floatEqual(t, "instanceMemory", fp.InstanceMemory, sq.Apps.PerProcessMemoryInMB)
				floatEqual(t, "totalAppLogRateLimit", fp.TotalAppLogRateLimit, sq.Apps.LogRateLimitInBytesPerSecond)
				floatEqual(t, "totalAppInstances", fp.TotalAppInstances, sq.Apps.TotalInstances)
				floatEqual(t, "totalAppTasks", fp.TotalAppTasks, sq.Apps.PerAppTasks)
				floatEqual(t, "totalServices", fp.TotalServices, sq.Services.TotalServiceInstances)
				floatEqual(t, "totalServiceKeys", fp.TotalServiceKeys, sq.Services.TotalServiceKeys)
				floatEqual(t, "totalRoutes", fp.TotalRoutes, sq.Routes.TotalRoutes)
				floatEqual(t, "totalRoutePorts", fp.TotalRoutePorts, sq.Routes.TotalReservedPorts)
			},
		},
		{
			name: "unlimited quota limits stay nil",
			sq:   createTestSpaceQuota("quota", "sq-guid", "org-guid"),
			check: func(t *testing.T, _ *res, got *v1alpha1.SpaceQuota) {
				fp := got.Spec.ForProvider
				if fp.AllowPaidServicePlans == nil || *fp.AllowPaidServicePlans {
					t.Errorf("expected allowPaidServicePlans false, got %v", fp.AllowPaidServicePlans)
				}
				for field, v := range map[string]*float64{
					"totalMemory":          fp.TotalMemory,
					"instanceMemory":       fp.InstanceMemory,
					"totalAppLogRateLimit": fp.TotalAppLogRateLimit,
					"totalAppInstances":    fp.TotalAppInstances,
					"totalAppTasks":        fp.TotalAppTasks,
					"totalServices":        fp.TotalServices,
					"totalServiceKeys":     fp.TotalServiceKeys,
					"totalRoutes":          fp.TotalRoutes,
					"totalRoutePorts":      fp.TotalRoutePorts,
				} {
					if v != nil {
						t.Errorf("expected %s to be nil, got %v", field, *v)
					}
				}
			},
		},
		{
			name: "spaces are sorted",
			sq:   createTestSpaceQuota("quota", "sq-guid", "org-guid", "space-b", "space-a"),
			check: func(t *testing.T, _ *res, got *v1alpha1.SpaceQuota) {
				spaces := got.Spec.ForProvider.Spaces
				if len(spaces) != 2 {
					t.Fatalf("expected 2 spaces, got %d", len(spaces))
				}
				if *spaces[0] != "space-a" || *spaces[1] != "space-b" {
					t.Errorf("expected [space-a space-b], got [%s %s]", *spaces[0], *spaces[1])
				}
			},
		},
		{
			name: "no org and no spaces relationship",
			sq:   createTestSpaceQuota("quota", "sq-guid", ""),
			check: func(t *testing.T, _ *res, got *v1alpha1.SpaceQuota) {
				if got.Spec.ForProvider.Org != nil {
					t.Errorf("expected nil org, got %v", *got.Spec.ForProvider.Org)
				}
				if got.Spec.ForProvider.Spaces != nil {
					t.Errorf("expected nil spaces, got %v", got.Spec.ForProvider.Spaces)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := convertSpaceQuota(tt.sq)
			if tt.check != nil {
				tt.check(t, tt.sq, got)
			}
		})
	}
}

func TestResolveSpaceReferences(t *testing.T) {
	spaces := mkcontainer.New()
	spaces.Store(
		&testSpace{guid: "space-a", name: "space-a-name"},
		&testSpace{guid: "space-b", name: "space-b-name"},
	)

	tests := []struct {
		name      string
		params    *v1alpha1.SpaceQuotaParameters
		wantErr   bool
		wantRefs  []string
		wantSpace []string
	}{
		{
			name:   "no spaces",
			params: &v1alpha1.SpaceQuotaParameters{},
		},
		{
			name: "all spaces resolved",
			params: &v1alpha1.SpaceQuotaParameters{
				Spaces: []*string{ptr.To("space-a"), ptr.To("space-b")},
			},
			wantRefs: []string{"space-a-name", "space-b-name"},
		},
		{
			name: "unresolved space keeps GUIDs",
			params: &v1alpha1.SpaceQuotaParameters{
				Spaces: []*string{ptr.To("space-a"), ptr.To("space-unknown")},
			},
			wantErr:   true,
			wantSpace: []string{"space-a", "space-unknown"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := resolveSpaceReferences(spaces, tt.params)
			if (err != nil) != tt.wantErr {
				t.Fatalf("resolveSpaceReferences() error = %v, wantErr %v", err, tt.wantErr)
			}
			if len(tt.params.SpacesRefs) != len(tt.wantRefs) {
				t.Fatalf("expected %d spacesRefs, got %d", len(tt.wantRefs), len(tt.params.SpacesRefs))
			}
			for i, want := range tt.wantRefs {
				if tt.params.SpacesRefs[i].Name != want {
					t.Errorf("expected spacesRefs[%d] %s, got %s", i, want, tt.params.SpacesRefs[i].Name)
				}
			}
			if len(tt.params.Spaces) != len(tt.wantSpace) {
				t.Fatalf("expected %d spaces, got %d", len(tt.wantSpace), len(tt.params.Spaces))
			}
			for i, want := range tt.wantSpace {
				if *tt.params.Spaces[i] != want {
					t.Errorf("expected spaces[%d] %s, got %s", i, want, *tt.params.Spaces[i])
				}
			}
		})
	}
}

func TestConvertSpaceQuotaResourceWithoutReferences(t *testing.T) {
	evHandler := &mockEventHandler{}
	sq := createTestSpaceQuota("quota", "sq-guid", "org-guid", "space-a")

	got := convertSpaceQuotaResource(context.Background(), nil, sq, evHandler, false)
	if got == nil {
		t.Fatal("expected a resource")
	}
	managed, ok := got.Resource().(*v1alpha1.SpaceQuota)
	if !ok {
		t.Fatalf("expected *v1alpha1.SpaceQuota, got %T", got.Resource())
	}
	if managed.Spec.ForProvider.Org == nil || *managed.Spec.ForProvider.Org != "org-guid" {
		t.Errorf("expected org GUID to be kept, got %v", managed.Spec.ForProvider.Org)
	}
	if managed.Spec.ForProvider.OrgRef != nil {
		t.Errorf("expected no orgRef, got %v", managed.Spec.ForProvider.OrgRef)
	}
	if len(managed.Spec.ForProvider.Spaces) != 1 || len(managed.Spec.ForProvider.SpacesRefs) != 0 {
		t.Errorf("expected space GUIDs to be kept, got spaces=%v spacesRefs=%v",
			managed.Spec.ForProvider.Spaces, managed.Spec.ForProvider.SpacesRefs)
	}
	if len(evHandler.warnings) != 0 {
		t.Errorf("expected no warnings, got %v", evHandler.warnings)
	}
}

func TestResolveOrgReferenceNoOrg(t *testing.T) {
	params := &v1alpha1.SpaceQuotaParameters{}
	if err := resolveOrgReference(context.Background(), nil, params); err != nil {
		t.Errorf("expected no error, got %v", err)
	}
	if params.OrgRef != nil {
		t.Errorf("expected no orgRef, got %v", params.OrgRef)
	}
}
