package org

import (
	"context"
	"net/http"
	"testing"

	"github.com/cloudfoundry/go-cfclient/v3/resource"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"

	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/cftest"
)

const (
	orgGUID = "11111111-2222-3333-4444-555555555555"
	orgName = "My Company Org_team-dev"
)

func testOrgs(*http.Request) any {
	return []*resource.Organization{
		{Name: orgName, Resource: resource.Resource{GUID: orgGUID}},
		{Name: "other-org", Resource: resource.Resource{GUID: "other-guid"}},
	}
}

func setup(t *testing.T, selected ...string) context.Context {
	t.Helper()
	viper.Reset()
	Reset()
	t.Cleanup(func() {
		viper.Reset()
		Reset()
	})
	viper.Set(param.GetName(), selected)
	return context.Background()
}

func TestGet_SelectsOrgs(t *testing.T) {
	tests := []struct {
		name     string
		selected []string
		wantIDs  []string
	}{
		{
			name:     "display value of a name changed by sanitization",
			selected: []string{orgName + " - [" + orgGUID + "]"},
			wantIDs:  []string{orgGUID},
		},
		{name: "GUID", selected: []string{"other-guid"}, wantIDs: []string{"other-guid"}},
		{name: "regex on CF name", selected: []string{"My Company.*"}, wantIDs: []string{orgGUID}},
		{name: "regex must match the whole name", selected: []string{"Org"}, wantIDs: []string{}},
		{name: "every org", selected: []string{".*"}, wantIDs: []string{orgGUID, "other-guid"}},
		{name: "typo matches nothing", selected: []string{"does-not-exist"}, wantIDs: []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := setup(t, tt.selected...)
			cfClient, srv := cftest.NewClient(t)
			srv.Handle("/v3/organizations", testOrgs)

			orgs, err := Get(ctx, cfClient)

			require.NoError(t, err)
			require.ElementsMatch(t, tt.wantIDs, orgs.AllIDs())
		})
	}
}

func TestGetK8sResourceNameByID(t *testing.T) {
	ctx := setup(t, ".*")
	cfClient, srv := cftest.NewClient(t)
	srv.Handle("/v3/organizations", testOrgs)

	name, err := GetK8sResourceNameByID(ctx, cfClient, orgGUID)
	require.NoError(t, err)
	require.Equal(t, "my-company-org-team-dev", name)

	_, err = GetK8sResourceNameByID(ctx, cfClient, "unknown")
	require.ErrorContains(t, err, "org reference not found")
}
