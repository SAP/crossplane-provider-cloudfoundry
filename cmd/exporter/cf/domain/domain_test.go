package domain

import (
	"context"
	"net/http"
	"testing"

	"github.com/SAP/xp-clifford/yaml"
	"github.com/cloudfoundry/go-cfclient/v3/resource"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"

	"github.com/SAP/crossplane-provider-cloudfoundry/apis/resources/v1alpha1"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/cftest"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/org"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/resources"
)

func setup(t *testing.T, orgs, domains []string) context.Context {
	t.Helper()
	viper.Reset()
	org.Reset()
	Reset()
	t.Cleanup(func() {
		viper.Reset()
		org.Reset()
		Reset()
	})
	viper.Set(org.KindName, orgs)
	if domains != nil {
		viper.Set(param.GetName(), domains)
	}
	return context.Background()
}

func handleOrgs(srv *cftest.Server) {
	srv.Handle("/v3/organizations", func(*http.Request) any {
		return []*resource.Organization{
			{Name: "my-org", Resource: resource.Resource{GUID: "org-1"}},
			{Name: "other-org", Resource: resource.Resource{GUID: "org-2"}},
		}
	})
}

func testDomains() []*resource.Domain {
	return []*resource.Domain{
		{Name: "shared.example.com", Resource: resource.Resource{GUID: "shared-1"}},
		{Name: "Apps_Dev.example.com", Resource: resource.Resource{GUID: "private-1"}, Relationships: ownedBy("org-1")},
		{Name: "prod.example.com", Resource: resource.Resource{GUID: "private-2"}, Relationships: ownedBy("org-1")},
		{Name: "other.example.com", Resource: resource.Resource{GUID: "private-3"}, Relationships: ownedBy("org-2")},
	}
}

func ownedBy(orgGUID string) resource.DomainRelationships {
	return resource.DomainRelationships{
		Organization: &resource.ToOneRelationship{Data: &resource.Relationship{GUID: orgGUID}},
	}
}

func TestGet_IncludesSharedDomains(t *testing.T) {
	tests := []struct {
		name    string
		orgs    []string
		wantIDs []string
	}{
		{name: "shared and selected org domains", orgs: []string{"my-org"}, wantIDs: []string{"shared-1", "shared-2", "private-1"}},
		{name: "shared domains without selected orgs", orgs: []string{"does-not-exist"}, wantIDs: []string{"shared-1", "shared-2"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := setup(t, tt.orgs, []string{".*"})
			cfClient, srv := cftest.NewClient(t)
			handleOrgs(srv)
			srv.Handle("/v3/domains", func(*http.Request) any {
				return []*resource.Domain{
					{Name: "shared.example.com", Resource: resource.Resource{GUID: "shared-1"}},
					{
						Name:          "empty-owner.example.com",
						Resource:      resource.Resource{GUID: "shared-2"},
						Relationships: resource.DomainRelationships{Organization: &resource.ToOneRelationship{}},
					},
					{Name: "private.example.com", Resource: resource.Resource{GUID: "private-1"}, Relationships: ownedBy("org-1")},
					{Name: "other.example.com", Resource: resource.Resource{GUID: "private-2"}, Relationships: ownedBy("org-2")},
				}
			})

			domains, err := Get(ctx, cfClient, resources.Options{})

			require.NoError(t, err)
			require.ElementsMatch(t, tt.wantIDs, domains.AllIDs())
		})
	}
}

func TestGet_SelectsDomains(t *testing.T) {
	tests := []struct {
		name    string
		domains []string
		wantIDs []string
	}{
		{
			name:    "display value of a name changed by sanitization",
			domains: []string{"Apps_Dev.example.com - [private-1]"},
			wantIDs: []string{"private-1"},
		},
		{name: "GUID", domains: []string{"private-2"}, wantIDs: []string{"private-2"}},
		{name: "regex on CF name", domains: []string{`prod\..*`}, wantIDs: []string{"private-2"}},
		{name: "regex on shared domain", domains: []string{"shared.*"}, wantIDs: []string{"shared-1"}},
		{name: "multiple values", domains: []string{"shared-1", `prod\..*`}, wantIDs: []string{"shared-1", "private-2"}},
		{name: "domain of an unselected org", domains: []string{"private-3"}, wantIDs: []string{}},
		{name: "no match", domains: []string{"does-not-exist"}, wantIDs: []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := setup(t, []string{"my-org"}, tt.domains)
			cfClient, srv := cftest.NewClient(t)
			handleOrgs(srv)
			srv.Handle("/v3/domains", func(*http.Request) any { return testDomains() })

			domains, err := Get(ctx, cfClient, resources.Options{})

			require.NoError(t, err)
			require.ElementsMatch(t, tt.wantIDs, domains.AllIDs())
		})
	}
}

func TestGet_SelectAll(t *testing.T) {
	ctx := setup(t, []string{"my-org"}, nil)
	cfClient, srv := cftest.NewClient(t)
	handleOrgs(srv)
	srv.Handle("/v3/domains", func(*http.Request) any { return testDomains() })

	domains, err := Get(ctx, cfClient, resources.Options{SelectAll: true})

	require.NoError(t, err)
	require.ElementsMatch(t, []string{"shared-1", "private-1", "private-2"}, domains.AllIDs())
}

func TestGet_IsCached(t *testing.T) {
	ctx := setup(t, []string{"my-org"}, []string{".*"})
	cfClient, srv := cftest.NewClient(t)
	handleOrgs(srv)
	srv.Handle("/v3/domains", func(*http.Request) any { return testDomains() })

	first, err := Get(ctx, cfClient, resources.Options{})
	require.NoError(t, err)
	second, err := Get(ctx, cfClient, resources.Options{})
	require.NoError(t, err)

	require.Equal(t, first.AllIDs(), second.AllIDs())
	require.Len(t, srv.Requests("/v3/domains"), 1, "domains must be listed only once")
}

func TestExportResolvesOrgReferences(t *testing.T) {
	ctx := setup(t, []string{"my-org"}, nil)
	cfClient, srv := cftest.NewClient(t)
	handleOrgs(srv)
	srv.Handle("/v3/domains", func(*http.Request) any {
		return []*resource.Domain{
			{Name: "shared.example.com", Resource: resource.Resource{GUID: "shared-1"}},
			{Name: "prod.example.com", Resource: resource.Resource{GUID: "private-2"}, Relationships: ownedBy("org-1")},
		}
	})

	evHandler := &recordingEventHandler{}
	require.NoError(t, domain{}.Export(ctx, cfClient, evHandler, resources.Options{SelectAll: true, ResolveReferences: true}))

	require.Empty(t, evHandler.warnings)
	require.Len(t, evHandler.resources, 2)
	byName := map[string]*v1alpha1.Domain{}
	for _, r := range evHandler.resources {
		withComment, ok := r.(*yaml.ResourceWithComment)
		require.True(t, ok, "expected *yaml.ResourceWithComment, got %T", r)
		managed, ok := withComment.Resource().(*v1alpha1.Domain)
		require.True(t, ok, "expected *v1alpha1.Domain, got %T", withComment.Resource())
		byName[managed.GetName()] = managed
	}
	require.Contains(t, byName, "shared.example.com")
	require.Equal(t, v1alpha1.OrgReference{}, byName["shared.example.com"].Spec.ForProvider.OrgReference)
	require.Contains(t, byName, "prod.example.com")
	private := byName["prod.example.com"].Spec.ForProvider
	require.Nil(t, private.Org)
	require.NotNil(t, private.OrgRef)
	wantOrgName, err := org.GetK8sResourceNameByID(ctx, cfClient, "org-1")
	require.NoError(t, err)
	require.Equal(t, wantOrgName, private.OrgRef.Name)
}

func TestExportWarnsWithoutDomains(t *testing.T) {
	ctx := setup(t, []string{"my-org"}, nil)
	cfClient, srv := cftest.NewClient(t)
	handleOrgs(srv)
	srv.Handle("/v3/domains", func(*http.Request) any { return []*resource.Domain{} })

	evHandler := &recordingEventHandler{}
	require.NoError(t, domain{}.Export(ctx, cfClient, evHandler, resources.Options{SelectAll: true}))

	require.Len(t, evHandler.warnings, 1)
	require.ErrorContains(t, evHandler.warnings[0], "no domains found")
	require.Empty(t, evHandler.resources)
}

func TestExportFailsWhenDomainsCannotBeListed(t *testing.T) {
	ctx := setup(t, []string{"my-org"}, nil)
	cfClient, srv := cftest.NewClient(t)
	handleOrgs(srv)

	err := domain{}.Export(ctx, cfClient, &recordingEventHandler{}, resources.Options{SelectAll: true})

	require.ErrorContains(t, err, "cannot get domains")
}
