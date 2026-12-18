package servicecredentialbinding

import (
	"context"
	"net/http"
	"testing"

	"github.com/cloudfoundry/go-cfclient/v3/client"
	"github.com/cloudfoundry/go-cfclient/v3/resource"
	cpresource "github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
	"k8s.io/utils/ptr"

	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/cftest"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/org"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/resources"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/serviceinstance"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/space"
)

const (
	keyBindingGUID = "11111111-1111-1111-1111-111111111111"
	appBindingGUID = "22222222-2222-2222-2222-222222222222"
)

type recordingEventHandler struct {
	warnings  []error
	resources []cpresource.Object
}

func (h *recordingEventHandler) Warn(err error) {
	h.warnings = append(h.warnings, err)
}

func (h *recordingEventHandler) Resource(r cpresource.Object) {
	h.resources = append(h.resources, r)
}

func (*recordingEventHandler) Stop() {}

func newBinding(guid, bindingType string, name *string, boundAppGUID string) *resource.ServiceCredentialBinding {
	b := &resource.ServiceCredentialBinding{
		Name:          name,
		Type:          bindingType,
		Resource:      resource.Resource{GUID: guid},
		Metadata:      &resource.Metadata{},
		LastOperation: resource.LastOperation{Type: "create", State: "succeeded"},
		Relationships: resource.ServiceCredentialBindingRelationships{
			ServiceInstance: &resource.ToOneRelationship{Data: &resource.Relationship{GUID: "si-1"}},
		},
	}
	if boundAppGUID != "" {
		b.Relationships.App = &resource.ToOneRelationship{Data: &resource.Relationship{GUID: boundAppGUID}}
	}
	return b
}

// setup selects every org, space and service instance, and the bindings
// matching the given selector values. It registers a fake CF API with a
// key binding and an unnamed app binding of the service instance si-1.
func setup(t *testing.T, bindings []string) (context.Context, *client.Client, *cftest.Server) {
	t.Helper()
	viper.Reset()
	org.Reset()
	space.Reset()
	serviceinstance.Reset()
	Reset()
	t.Cleanup(func() {
		viper.Reset()
		org.Reset()
		space.Reset()
		serviceinstance.Reset()
		Reset()
	})
	viper.Set(org.KindName, []string{".*"})
	viper.Set(space.KindName, []string{".*"})
	viper.Set(serviceinstance.KindName, []string{".*"})
	viper.Set(param.GetName(), bindings)

	cfClient, srv := cftest.NewClient(t)
	srv.Handle("/v3/organizations", func(*http.Request) any {
		return []*resource.Organization{{Name: "my-org", Resource: resource.Resource{GUID: "org-1"}}}
	})
	srv.Handle("/v3/spaces", func(*http.Request) any {
		return []*resource.Space{{Name: "my-space", Resource: resource.Resource{GUID: "space-1"}}}
	})
	srv.Handle("/v3/service_instances", func(*http.Request) any {
		return []*resource.ServiceInstance{{Name: "my-db", Resource: resource.Resource{GUID: "si-1"}}}
	})
	srv.Handle("/v3/service_credential_bindings", func(r *http.Request) any {
		require.True(t, cftest.HasFilter(r, "service_instance_guids", "si-1"), "bindings must be filtered by the selected service instances: %s", r.URL.RawQuery)
		require.True(t, cftest.HasFilter(r, "include", "app"), "bound apps must be included: %s", r.URL.RawQuery)
		return cftest.Response{
			Resources: []*resource.ServiceCredentialBinding{
				newBinding(keyBindingGUID, typeKey, ptr.To("ci-key"), ""),
				newBinding(appBindingGUID, typeApp, nil, "app-1"),
			},
			Included: resource.ServiceCredentialBindingIncluded{
				Apps: []*resource.App{{Name: "worker", Resource: resource.Resource{GUID: "app-1"}}},
			},
		}
	})
	return context.Background(), cfClient, srv
}

func TestGet_SelectsServiceCredentialBindings(t *testing.T) {
	tests := []struct {
		name     string
		bindings []string
		wantIDs  []string
	}{
		{name: "display value", bindings: []string{"ci-key - [" + keyBindingGUID + "]"}, wantIDs: []string{keyBindingGUID}},
		{name: "GUID", bindings: []string{appBindingGUID}, wantIDs: []string{appBindingGUID}},
		{name: "regex on CF name", bindings: []string{"ci-.*"}, wantIDs: []string{keyBindingGUID}},
		{name: "regex on bound app name of an unnamed app binding", bindings: []string{"worker"}, wantIDs: []string{appBindingGUID}},
		{name: "typo matches nothing", bindings: []string{"does-not-exist"}, wantIDs: []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cfClient, _ := setup(t, tt.bindings)

			bindings, err := Get(ctx, cfClient, resources.Options{})

			require.NoError(t, err)
			require.ElementsMatch(t, tt.wantIDs, bindings.AllIDs())
		})
	}
}

func TestGet_NoServiceInstancesListsNoBindings(t *testing.T) {
	ctx, cfClient, srv := setup(t, []string{".*"})
	viper.Set(serviceinstance.KindName, []string{"does-not-exist"})

	bindings, err := Get(ctx, cfClient, resources.Options{})

	require.NoError(t, err)
	require.Zero(t, bindings.Len())
	require.Empty(t, srv.Requests("/v3/service_credential_bindings"), "no bindings must be listed without selected service instances")
}

func TestExportNamesAreUniqueAndStable(t *testing.T) {
	for _, options := range []resources.Options{{}, {SelectAll: true}} {
		ctx, cfClient, _ := setup(t, []string{".*"})
		evHandler := &recordingEventHandler{}

		require.NoError(t, serviceCredentialBinding{}.Export(ctx, cfClient, evHandler, options))

		require.Empty(t, evHandler.warnings)
		names := make([]string, len(evHandler.resources))
		for i, r := range evHandler.resources {
			names[i] = r.GetName()
		}
		require.Equal(t, []string{
			"ci-key.x11111111-1111-1111-1111-111111111111",
			"worker.x22222222-2222-2222-2222-222222222222",
		}, names)
	}
}
