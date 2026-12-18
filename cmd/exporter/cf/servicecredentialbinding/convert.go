package servicecredentialbinding

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/SAP/crossplane-provider-cloudfoundry/apis/resources/v1alpha1"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/metadata"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/resources"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/serviceinstance"

	"github.com/SAP/xp-clifford/cli/export"
	"github.com/SAP/xp-clifford/erratt"
	"github.com/SAP/xp-clifford/yaml"
	"github.com/cloudfoundry/go-cfclient/v3/client"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// convertServiceCredentialBindingResource converts a CF service credential
// binding to a Crossplane ServiceCredentialBinding resource. The
// credentials and parameters of the binding are never exported, as they
// can contain secrets. A warning comment explains how to publish the
// credentials to the cluster instead.
func convertServiceCredentialBindingResource(ctx context.Context, cfClient *client.Client, binding *res, evHandler export.EventHandler, resolveReferences bool) *yaml.ResourceWithComment {
	slog.Debug("converting servicecredentialbinding", "name", binding.GetDisplayName())

	managedBinding := &v1alpha1.ServiceCredentialBinding{
		TypeMeta: metav1.TypeMeta{
			Kind:       v1alpha1.ServiceCredentialBindingKind,
			APIVersion: v1alpha1.CRDGroupVersion.String(),
		},
		ObjectMeta: metav1.ObjectMeta{
			Name: binding.GenerateK8sResourceName(),
			Annotations: map[string]string{
				"crossplane.io/external-name": binding.GetExternalName(),
			},
		},
		Spec: v1alpha1.ServiceCredentialBindingSpec{
			ClusterManagedResourceSpec: xpv2.ClusterManagedResourceSpec{
				ManagementPolicies: []xpv2.ManagementAction{
					xpv2.ManagementActionObserve,
				},
			},
			ForProvider: v1alpha1.ServiceCredentialBindingParameters{
				Type:            binding.Type,
				Name:            binding.Name,
				ServiceInstance: &binding.Relationships.ServiceInstance.Data.GUID,
				ResourceMetadata: v1alpha1.ResourceMetadata{
					Annotations: metadata.StripDefaultTags(binding.Metadata.Annotations),
					Labels:      metadata.StripDefaultTags(binding.Metadata.Labels),
				},
			},
		},
	}
	bindingWithComment := yaml.NewResourceWithComment(managedBinding)
	bindingWithComment.CloneComment(binding.ResourceWithComment)
	addWarnings(binding, bindingWithComment, evHandler)

	if guid := appGUID(binding.ServiceCredentialBinding); guid != "" {
		managedBinding.Spec.ForProvider.App = &guid
	}

	if resolveReferences {
		resolveReferencesOf(ctx, cfClient, binding, &managedBinding.Spec.ForProvider, evHandler)
	}
	return bindingWithComment
}

// addWarnings adds the warnings about the exported binding as comments.
// Credentials are never exported, so every binding gets a warning on how
// to publish them to the cluster.
func addWarnings(binding *res, bindingWithComment *yaml.ResourceWithComment, evHandler export.EventHandler) {
	if binding.Type != typeApp && binding.Type != typeKey {
		erra := erratt.New(fmt.Sprintf("unsupported service credential binding type: %s", binding.Type)).With("servicecredentialbinding-name", binding.GenerateK8sResourceName())
		evHandler.Warn(erra)
		bindingWithComment.AddComment(fmt.Sprintf(resources.WarnUnsupportedServiceCredentialBinding, binding.Type))
	}
	if binding.Type == typeKey && (binding.Name == nil || *binding.Name == "") {
		bindingWithComment.AddComment(resources.WarnMissingServiceCredentialBindingName)
	}
	if lastOperation := binding.LastOperation; lastOperation.State != v1alpha1.LastOperationSucceeded {
		bindingWithComment.AddComment(fmt.Sprintf(resources.WarnServiceCredentialBindingNotUsable, lastOperation.Type, lastOperation.State))
	}
	bindingWithComment.AddComment(resources.WarnServiceCredentialBindingSecrets)
}

// resolveReferencesOf replaces the service instance and app GUIDs with
// references to the exported ServiceInstance and App resources.
func resolveReferencesOf(ctx context.Context, cfClient *client.Client, binding *res, forProvider *v1alpha1.ServiceCredentialBindingParameters, evHandler export.EventHandler) {
	name, err := serviceinstance.GetK8sResourceNameByID(ctx, cfClient, *forProvider.ServiceInstance)
	if err != nil {
		evHandler.Warn(erratt.Errorf("cannot resolve service instance reference: %w", err).With("servicecredentialbinding-name", binding.GenerateK8sResourceName()))
	} else {
		forProvider.ServiceInstanceRef = &xpv2.Reference{Name: name}
		forProvider.ServiceInstance = nil
	}

	if forProvider.App == nil {
		return
	}
	if binding.app == nil {
		evHandler.Warn(erratt.New("cannot resolve app reference: app not found", "GUID", *forProvider.App).With("servicecredentialbinding-name", binding.GenerateK8sResourceName()))
		return
	}
	// Must match the name of the exported App resource.
	name, err = resources.GenerateK8sResourceName(binding.app.GUID, binding.app.Name)
	if err != nil {
		evHandler.Warn(erratt.Errorf("cannot resolve app reference: %w", err).With("servicecredentialbinding-name", binding.GenerateK8sResourceName()))
		return
	}
	forProvider.AppRef = &xpv2.Reference{Name: name}
	forProvider.App = nil
}
