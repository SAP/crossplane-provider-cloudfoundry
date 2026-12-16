package servicecredentialbinding

import (
	"context"
	"testing"

	"github.com/SAP/xp-clifford/yaml"
	"github.com/cloudfoundry/go-cfclient/v3/resource"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"github.com/stretchr/testify/require"
	"k8s.io/utils/ptr"

	"github.com/SAP/crossplane-provider-cloudfoundry/apis/resources/v1alpha1"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/cftest"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/resources"
)

const crdFile = "cloudfoundry.crossplane.io_servicecredentialbindings.yaml"

func newRes(b *resource.ServiceCredentialBinding, boundApp *resource.App) *res {
	return &res{
		ServiceCredentialBinding: b,
		app:                      boundApp,
		ResourceWithComment:      yaml.NewResourceWithComment(nil),
	}
}

func TestConvertServiceCredentialBindingResourcePassesSchemaValidation(t *testing.T) {
	worker := &resource.App{Name: "worker", Resource: resource.Resource{GUID: "app-1"}}
	tests := []struct {
		name     string
		binding  *res
		wantName *string
		wantApp  *string
	}{
		{
			name:     "key binding",
			binding:  newRes(newBinding(keyBindingGUID, typeKey, ptr.To("ci-key"), ""), nil),
			wantName: ptr.To("ci-key"),
		},
		{
			name:    "app binding",
			binding: newRes(newBinding(appBindingGUID, typeApp, nil, "app-1"), worker),
			wantApp: ptr.To("app-1"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			evHandler := &recordingEventHandler{}

			got := convertServiceCredentialBindingResource(context.Background(), nil, tt.binding, evHandler, false)

			managed, ok := got.Resource().(*v1alpha1.ServiceCredentialBinding)
			require.True(t, ok, "expected *v1alpha1.ServiceCredentialBinding, got %T", got.Resource())
			require.Empty(t, evHandler.warnings)
			comment, commented := got.Comment()
			require.True(t, commented, "a binding must be commented out until its connection secret is configured")
			require.Equal(t, resources.WarnServiceCredentialBindingSecrets+"\n", comment)
			require.Nil(t, managed.Spec.WriteConnectionSecretToReference, "the connection secret must be configured by the user")
			require.Equal(t, tt.binding.GUID, managed.GetAnnotations()["crossplane.io/external-name"])
			require.Equal(t, xpv2.ManagementPolicies{xpv2.ManagementActionObserve}, managed.Spec.ManagementPolicies)

			forProvider := managed.Spec.ForProvider
			require.Equal(t, tt.binding.Type, forProvider.Type)
			require.Equal(t, tt.wantName, forProvider.Name)
			require.Equal(t, ptr.To("si-1"), forProvider.ServiceInstance)
			require.Equal(t, tt.wantApp, forProvider.App)
			require.Nil(t, forProvider.Parameters, "parameters must not be exported")
			cftest.ValidateAgainstCRD(t, managed, v1alpha1.ServiceCredentialBindingGroupVersionKind, crdFile)
		})
	}
}

func TestConvertServiceCredentialBindingResourceDoesNotExportSecrets(t *testing.T) {
	got := convertServiceCredentialBindingResource(context.Background(), nil, newRes(newBinding(keyBindingGUID, typeKey, ptr.To("ci-key"), ""), nil), &recordingEventHandler{}, false)

	manifest, err := yaml.Marshal(got)

	require.NoError(t, err)
	require.NotContains(t, manifest, "credentials:")
	require.NotContains(t, manifest, "parameters:")
	require.NotContains(t, manifest, "writeConnectionSecretToRef:")
	require.Contains(t, manifest, "# WARNING: service credential binding credentials and parameters are NOT exported.")
	require.Contains(t, manifest, "# kind: ServiceCredentialBinding", "the binding must be commented out")
}

func TestConvertServiceCredentialBindingResourceWarnings(t *testing.T) {
	tests := []struct {
		name         string
		binding      *resource.ServiceCredentialBinding
		wantComment  string
		wantWarnings int
	}{
		{
			name:         "unsupported type",
			binding:      newBinding(keyBindingGUID, "volume", ptr.To("vol"), ""),
			wantComment:  "WARNING: unsupported service credential binding type: volume",
			wantWarnings: 1,
		},
		{
			name:        "key binding without name",
			binding:     newBinding(keyBindingGUID, typeKey, nil, ""),
			wantComment: resources.WarnMissingServiceCredentialBindingName,
		},
		{
			name: "failed last operation",
			binding: func() *resource.ServiceCredentialBinding {
				b := newBinding(keyBindingGUID, typeKey, ptr.To("ci-key"), "")
				b.LastOperation = resource.LastOperation{Type: "create", State: "failed"}
				return b
			}(),
			wantComment: "WARNING: service credential binding is not in a usable state, last operation: create failed",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			evHandler := &recordingEventHandler{}

			got := convertServiceCredentialBindingResource(context.Background(), nil, newRes(tt.binding, nil), evHandler, false)

			require.Len(t, evHandler.warnings, tt.wantWarnings)
			comment, commented := got.Comment()
			require.True(t, commented)
			require.Contains(t, comment, tt.wantComment)
			require.Contains(t, comment, resources.WarnServiceCredentialBindingSecrets)
		})
	}
}

func TestConvertServiceCredentialBindingResourceResolvesReferences(t *testing.T) {
	ctx, cfClient, _ := setup(t, []string{".*"})
	bindings, err := Get(ctx, cfClient, resources.Options{})
	require.NoError(t, err)

	t.Run("app binding", func(t *testing.T) {
		evHandler := &recordingEventHandler{}

		got := convertServiceCredentialBindingResource(ctx, cfClient, bindings.Get(appBindingGUID), evHandler, true)

		forProvider := got.Resource().(*v1alpha1.ServiceCredentialBinding).Spec.ForProvider
		require.Empty(t, evHandler.warnings)
		require.Nil(t, forProvider.ServiceInstance)
		require.Equal(t, &xpv2.Reference{Name: "my-db.si-1"}, forProvider.ServiceInstanceRef)
		require.Nil(t, forProvider.App)
		require.Equal(t, &xpv2.Reference{Name: "worker.app-1"}, forProvider.AppRef)
	})
	t.Run("bound app not found keeps the app GUID", func(t *testing.T) {
		evHandler := &recordingEventHandler{}
		binding := newRes(newBinding(appBindingGUID, typeApp, nil, "unknown-app"), nil)

		got := convertServiceCredentialBindingResource(ctx, cfClient, binding, evHandler, true)

		forProvider := got.Resource().(*v1alpha1.ServiceCredentialBinding).Spec.ForProvider
		require.Len(t, evHandler.warnings, 1)
		require.ErrorContains(t, evHandler.warnings[0], "cannot resolve app reference")
		require.Equal(t, ptr.To("unknown-app"), forProvider.App)
		require.Nil(t, forProvider.AppRef)
		require.Equal(t, &xpv2.Reference{Name: "my-db.si-1"}, forProvider.ServiceInstanceRef)
	})
	t.Run("service instance not found keeps the service instance GUID", func(t *testing.T) {
		evHandler := &recordingEventHandler{}
		binding := newBinding(keyBindingGUID, typeKey, ptr.To("ci-key"), "")
		binding.Relationships.ServiceInstance.Data.GUID = "unknown-si"

		got := convertServiceCredentialBindingResource(ctx, cfClient, newRes(binding, nil), evHandler, true)

		forProvider := got.Resource().(*v1alpha1.ServiceCredentialBinding).Spec.ForProvider
		require.Len(t, evHandler.warnings, 1)
		require.ErrorContains(t, evHandler.warnings[0], "service instance reference not found")
		require.Equal(t, ptr.To("unknown-si"), forProvider.ServiceInstance)
		require.Nil(t, forProvider.ServiceInstanceRef)
	})
}
