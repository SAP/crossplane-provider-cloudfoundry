package orgquota

import (
	"context"
	"net/http"
	"testing"

	"github.com/SAP/xp-clifford/yaml"
	"github.com/cloudfoundry/go-cfclient/v3/resource"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
	"k8s.io/utils/ptr"

	"github.com/SAP/crossplane-provider-cloudfoundry/apis/resources/v1alpha1"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/cftest"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/org"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/resources"
)

func setup(t *testing.T, orgs, orgQuotas []string) {
	t.Helper()
	reset := func() {
		viper.Reset()
		org.Reset()
		Reset()
	}
	reset()
	t.Cleanup(reset)
	viper.Set(org.KindName, orgs)
	if orgQuotas != nil {
		viper.Set(param.GetName(), orgQuotas)
	}
}

func testOrgQuotas() []*resource.OrganizationQuota {
	return []*resource.OrganizationQuota{
		createTestOrgQuota("My Quota_dev", "oq-1", "org-1").OrganizationQuota,
		createTestOrgQuota("prod", "oq-2", "org-1", "org-other").OrganizationQuota,
	}
}

func handleOrgs(srv *cftest.Server) {
	srv.Handle("/v3/organizations", func(*http.Request) any {
		return []*resource.Organization{{Name: "my-org", Resource: resource.Resource{GUID: "org-1"}}}
	})
}

func TestGet_SelectsOrgQuotas(t *testing.T) {
	tests := []struct {
		name      string
		orgs      []string
		orgQuotas []string
		wantIDs   []string
	}{
		{
			name:      "display value of a name changed by sanitization",
			orgs:      []string{".*"},
			orgQuotas: []string{"My Quota_dev - [oq-1]"},
			wantIDs:   []string{"oq-1"},
		},
		{name: "GUID", orgs: []string{".*"}, orgQuotas: []string{"oq-2"}, wantIDs: []string{"oq-2"}},
		{name: "regex on CF name", orgs: []string{".*"}, orgQuotas: []string{"prod"}, wantIDs: []string{"oq-2"}},
		{name: "org typo exports no org quotas", orgs: []string{"does-not-exist"}, orgQuotas: []string{".*"}, wantIDs: []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setup(t, tt.orgs, tt.orgQuotas)
			cfClient, srv := cftest.NewClient(t)
			handleOrgs(srv)
			srv.Handle("/v3/organization_quotas", func(r *http.Request) any {
				require.True(t, cftest.HasFilter(r, "organization_guids", "org-1"), "org quotas must be filtered by the selected orgs: %s", r.URL.RawQuery)
				return testOrgQuotas()
			})

			orgQuotas, err := Get(context.Background(), cfClient, resources.Options{})

			require.NoError(t, err)
			require.ElementsMatch(t, tt.wantIDs, orgQuotas.AllIDs())
			if tt.orgs[0] == "does-not-exist" {
				require.Empty(t, srv.Requests("/v3/organization_quotas"), "no org quotas must be listed without selected orgs")
			}
		})
	}
}

func TestGet_SelectAll(t *testing.T) {
	setup(t, []string{".*"}, nil)
	cfClient, srv := cftest.NewClient(t)
	handleOrgs(srv)
	srv.Handle("/v3/organization_quotas", func(*http.Request) any { return testOrgQuotas() })

	orgQuotas, err := Get(context.Background(), cfClient, resources.Options{SelectAll: true})

	require.NoError(t, err)
	require.Equal(t, []string{"oq-1", "oq-2"}, orgQuotas.AllIDs())
}

func TestExportKeepsEveryOrgGUID(t *testing.T) {
	setup(t, []string{".*"}, nil)
	cfClient, srv := cftest.NewClient(t)
	handleOrgs(srv)
	srv.Handle("/v3/organization_quotas", func(*http.Request) any {
		return []*resource.OrganizationQuota{createTestOrgQuota("prod", "oq-2", "org-other", "org-1").OrganizationQuota}
	})

	evHandler := &mockEventHandler{}
	require.NoError(t, orgQuota{}.Export(context.Background(), cfClient, evHandler, resources.Options{SelectAll: true, ResolveReferences: true}))

	require.Empty(t, evHandler.warnings)
	require.Len(t, evHandler.resources, 1)
	withComment, ok := evHandler.resources[0].(*yaml.ResourceWithComment)
	require.True(t, ok, "expected *yaml.ResourceWithComment, got %T", evHandler.resources[0])
	managed, ok := withComment.Resource().(*v1alpha1.OrgQuota)
	require.True(t, ok, "expected *v1alpha1.OrgQuota, got %T", withComment.Resource())
	require.Equal(t, "prod.oq-2", managed.GetName())
	require.Equal(t, []*string{ptr.To("org-1"), ptr.To("org-other")}, managed.Spec.ForProvider.Orgs)
}

func TestExportWarnsWithoutOrgQuotas(t *testing.T) {
	setup(t, []string{".*"}, nil)
	cfClient, srv := cftest.NewClient(t)
	handleOrgs(srv)
	srv.Handle("/v3/organization_quotas", func(*http.Request) any { return []*resource.OrganizationQuota{} })

	evHandler := &mockEventHandler{}
	require.NoError(t, orgQuota{}.Export(context.Background(), cfClient, evHandler, resources.Options{SelectAll: true}))

	require.Len(t, evHandler.warnings, 1)
	require.ErrorContains(t, evHandler.warnings[0], "no org quota found")
	require.Empty(t, evHandler.resources)
}
