package orgquota

import (
	"testing"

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
	crdFile = "cloudfoundry.crossplane.io_orgquotas.yaml"

	quotaGUID = "11111111-2222-3333-4444-555555555555"
	// quotaK8sName is the GUID-suffixed name generated for quotaGUID. The
	// GUID starts with a digit, so it gets an "x" prefix.
	quotaK8sName = "my-quota.x11111111-2222-3333-4444-555555555555"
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

func createTestOrgQuota(name, guid string, orgGUIDs ...string) *res {
	oq := &resource.OrganizationQuota{
		Name: name,
		Resource: resource.Resource{
			GUID: guid,
		},
	}
	for _, g := range orgGUIDs {
		oq.Relationships.Organizations.Data = append(oq.Relationships.Organizations.Data, resource.Relationship{GUID: g})
	}
	return &res{
		OrganizationQuota:   oq,
		ResourceWithComment: yaml.NewResourceWithComment(nil),
	}
}

// wantOrgQuota returns the expected OrgQuota of a quota named My_Quota
// with the given parameters.
func wantOrgQuota(forProvider v1alpha1.OrgQuotaParameters) *v1alpha1.OrgQuota {
	return &v1alpha1.OrgQuota{
		TypeMeta: metav1.TypeMeta{
			Kind:       v1alpha1.OrgQuota_Kind,
			APIVersion: v1alpha1.CRDGroupVersion.String(),
		},
		ObjectMeta: metav1.ObjectMeta{
			Name: quotaK8sName,
			Annotations: map[string]string{
				"crossplane.io/external-name": quotaGUID,
			},
		},
		Spec: v1alpha1.OrgQuotaSpec{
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

func TestConvertOrgQuotaResource(t *testing.T) {
	tests := []struct {
		name string
		oq   *res
		want *v1alpha1.OrgQuota
	}{
		{
			name: "unlimited quota keeps limits unset",
			oq:   createTestOrgQuota("My_Quota", quotaGUID),
			want: wantOrgQuota(v1alpha1.OrgQuotaParameters{
				Name:                  ptr.To("My_Quota"),
				AllowPaidServicePlans: ptr.To(false),
			}),
		},
		{
			name: "all quota limits set",
			oq: func() *res {
				oq := createTestOrgQuota("My_Quota", quotaGUID)
				oq.Apps = resource.AppsQuota{
					TotalMemoryInMB:              ptr.To(10240),
					PerProcessMemoryInMB:         ptr.To(2048),
					LogRateLimitInBytesPerSecond: ptr.To(1000),
					TotalInstances:               ptr.To(25),
					PerAppTasks:                  ptr.To(5),
				}
				oq.Services = resource.ServicesQuota{
					PaidServicesAllowed:   true,
					TotalServiceInstances: ptr.To(10),
					TotalServiceKeys:      ptr.To(20),
				}
				oq.Routes = resource.RoutesQuota{
					TotalRoutes:        ptr.To(30),
					TotalReservedPorts: ptr.To(0),
				}
				oq.Domains = resource.DomainsQuota{
					TotalDomains: ptr.To(3),
				}
				return oq
			}(),
			want: wantOrgQuota(v1alpha1.OrgQuotaParameters{
				Name:                  ptr.To("My_Quota"),
				AllowPaidServicePlans: ptr.To(true),
				TotalMemory:           ptr.To(10240.0),
				InstanceMemory:        ptr.To(2048.0),
				TotalAppLogRateLimit:  ptr.To(1000.0),
				TotalAppInstances:     ptr.To(25.0),
				TotalAppTasks:         ptr.To(5.0),
				TotalServices:         ptr.To(10.0),
				TotalServiceKeys:      ptr.To(20.0),
				TotalRoutes:           ptr.To(30.0),
				TotalRoutePorts:       ptr.To(0.0),
				TotalPrivateDomains:   ptr.To(3.0),
			}),
		},
		{
			name: "orgs are sorted",
			oq:   createTestOrgQuota("My_Quota", quotaGUID, "org-b", "org-a"),
			want: wantOrgQuota(v1alpha1.OrgQuotaParameters{
				Name:                  ptr.To("My_Quota"),
				AllowPaidServicePlans: ptr.To(false),
				Orgs:                  []*string{ptr.To("org-a"), ptr.To("org-b")},
			}),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := require.New(t)

			got := convertOrgQuotaResource(tt.oq)

			_, commented := got.Comment()
			r.False(commented, "a convertible org quota must not be commented out")
			managed, ok := got.Resource().(*v1alpha1.OrgQuota)
			r.True(ok, "expected *v1alpha1.OrgQuota, got %T", got.Resource())
			r.Equal(tt.want, managed)
			cftest.ValidateAgainstCRD(t, managed, v1alpha1.OrgQuota_GroupVersionKind, crdFile)
		})
	}
}

func TestConvertOrgQuotaResourceKeepsComments(t *testing.T) {
	oq := createTestOrgQuota("My_Quota", quotaGUID)
	oq.AddComment("source comment")

	got := convertOrgQuotaResource(oq)

	comment, commented := got.Comment()
	require.True(t, commented)
	require.Contains(t, comment, "source comment")
}
