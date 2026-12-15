package spacequota

import (
	"context"
	"testing"

	"github.com/SAP/xp-clifford/erratt"
	"github.com/SAP/xp-clifford/yaml"
	"github.com/cloudfoundry/go-cfclient/v3/resource"
	cpresource "github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/SAP/crossplane-provider-cloudfoundry/apis/resources/v1alpha1"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/cftest"
)

const (
	crdFile = "cloudfoundry.crossplane.io_spacequotas.yaml"

	quotaGUID = "11111111-2222-3333-4444-555555555555"
	// quotaK8sName is the GUID-suffixed name generated for quotaGUID. The
	// GUID starts with a digit, so it gets an "x" prefix.
	quotaK8sName = "my-quota.x11111111-2222-3333-4444-555555555555"
	orgGUID      = "org-guid"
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

// wantSpaceQuota returns the expected SpaceQuota of a quota named My_Quota
// with the given parameters.
func wantSpaceQuota(forProvider v1alpha1.SpaceQuotaParameters) *v1alpha1.SpaceQuota {
	return &v1alpha1.SpaceQuota{
		TypeMeta: metav1.TypeMeta{
			Kind:       v1alpha1.SpaceQuota_Kind,
			APIVersion: v1alpha1.CRDGroupVersion.String(),
		},
		ObjectMeta: metav1.ObjectMeta{
			Name: quotaK8sName,
			Annotations: map[string]string{
				"crossplane.io/external-name": quotaGUID,
			},
		},
		Spec: v1alpha1.SpaceQuotaSpec{
			ClusterManagedResourceSpec: xpv2.ClusterManagedResourceSpec{
				ManagementPolicies: []xpv2.ManagementAction{xpv2.ManagementActionObserve},
			},
			ForProvider: forProvider,
		},
	}
}

func TestIntToFloat(t *testing.T) {
	r := require.New(t)

	r.Nil(intToFloat(nil))
	r.Equal(ptr.To(0.0), intToFloat(ptr.To(0)))
	r.Equal(ptr.To(1024.0), intToFloat(ptr.To(1024)))
}

func TestConvertSpaceQuotaResource(t *testing.T) {
	tests := []struct {
		name string
		sq   *res
		want *v1alpha1.SpaceQuota
	}{
		{
			name: "unlimited quota keeps limits unset",
			sq:   createTestSpaceQuota("My_Quota", quotaGUID, orgGUID),
			want: wantSpaceQuota(v1alpha1.SpaceQuotaParameters{
				Name:                  ptr.To("My_Quota"),
				AllowPaidServicePlans: ptr.To(false),
				Org:                   ptr.To(orgGUID),
			}),
		},
		{
			name: "all quota limits set",
			sq: func() *res {
				sq := createTestSpaceQuota("My_Quota", quotaGUID, orgGUID)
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
			want: wantSpaceQuota(v1alpha1.SpaceQuotaParameters{
				Name:                  ptr.To("My_Quota"),
				AllowPaidServicePlans: ptr.To(true),
				Org:                   ptr.To(orgGUID),
				TotalMemory:           ptr.To(10240.0),
				InstanceMemory:        ptr.To(2048.0),
				TotalAppLogRateLimit:  ptr.To(1000.0),
				TotalAppInstances:     ptr.To(25.0),
				TotalAppTasks:         ptr.To(5.0),
				TotalServices:         ptr.To(10.0),
				TotalServiceKeys:      ptr.To(20.0),
				TotalRoutes:           ptr.To(30.0),
				TotalRoutePorts:       ptr.To(4.0),
			}),
		},
		{
			name: "spaces are sorted",
			sq:   createTestSpaceQuota("My_Quota", quotaGUID, orgGUID, "space-b", "space-a"),
			want: wantSpaceQuota(v1alpha1.SpaceQuotaParameters{
				Name:                  ptr.To("My_Quota"),
				AllowPaidServicePlans: ptr.To(false),
				Org:                   ptr.To(orgGUID),
				Spaces:                []*string{ptr.To("space-a"), ptr.To("space-b")},
			}),
		},
		{
			name: "no org and no spaces relationship",
			sq:   createTestSpaceQuota("My_Quota", quotaGUID, ""),
			want: wantSpaceQuota(v1alpha1.SpaceQuotaParameters{
				Name:                  ptr.To("My_Quota"),
				AllowPaidServicePlans: ptr.To(false),
			}),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := require.New(t)
			evHandler := &mockEventHandler{}

			got := convertSpaceQuotaResource(context.Background(), nil, tt.sq, evHandler, false)

			r.Empty(evHandler.warnings)
			_, commented := got.Comment()
			r.False(commented, "a convertible space quota must not be commented out")
			managed, ok := got.Resource().(*v1alpha1.SpaceQuota)
			r.True(ok, "expected *v1alpha1.SpaceQuota, got %T", got.Resource())
			r.Equal(tt.want, managed)
			cftest.ValidateAgainstCRD(t, managed, v1alpha1.SpaceQuota_GroupVersionKind, crdFile)
		})
	}
}

func TestConvertSpaceQuotaResourceKeepsComments(t *testing.T) {
	sq := createTestSpaceQuota("My_Quota", quotaGUID, orgGUID)
	sq.AddComment("source comment")

	got := convertSpaceQuotaResource(context.Background(), nil, sq, &mockEventHandler{}, false)

	comment, commented := got.Comment()
	require.True(t, commented)
	require.Contains(t, comment, "source comment")
}

func TestResolveSpaceReferences(t *testing.T) {
	spaceNames := map[string]string{
		"space-a": "space-a-name",
		"space-b": "space-b-name",
	}
	nameByID := func(id string) (string, error) {
		name, ok := spaceNames[id]
		if !ok {
			return "", erratt.New("space reference not found", "GUID", id)
		}
		return name, nil
	}

	tests := []struct {
		name    string
		params  *v1alpha1.SpaceQuotaParameters
		wantErr bool
		want    *v1alpha1.SpaceQuotaParameters
	}{
		{
			name:   "no spaces",
			params: &v1alpha1.SpaceQuotaParameters{},
			want:   &v1alpha1.SpaceQuotaParameters{},
		},
		{
			name: "all spaces resolved",
			params: &v1alpha1.SpaceQuotaParameters{
				Spaces: []*string{ptr.To("space-a"), ptr.To("space-b")},
			},
			want: &v1alpha1.SpaceQuotaParameters{
				SpacesRefs: []xpv2.Reference{{Name: "space-a-name"}, {Name: "space-b-name"}},
			},
		},
		{
			// Crossplane overwrites spaces from spacesRefs, so a partial
			// resolution would unassign the quota from the unresolved spaces.
			name: "unresolved space keeps every GUID",
			params: &v1alpha1.SpaceQuotaParameters{
				Spaces: []*string{ptr.To("space-a"), ptr.To("space-unknown")},
			},
			wantErr: true,
			want: &v1alpha1.SpaceQuotaParameters{
				Spaces: []*string{ptr.To("space-a"), ptr.To("space-unknown")},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := resolveSpaceReferences(tt.params, nameByID)

			if tt.wantErr {
				require.ErrorContains(t, err, "space reference not found")
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tt.want, tt.params)
		})
	}
}

func TestResolveOrgReferenceNoOrg(t *testing.T) {
	params := &v1alpha1.SpaceQuotaParameters{}

	require.NoError(t, resolveOrgReference(context.Background(), nil, params))
	require.Nil(t, params.OrgRef)
}
