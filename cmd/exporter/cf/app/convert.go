// Package app implements Cloud Foundry App resource export functionality.
package app

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/SAP/crossplane-provider-cloudfoundry/apis/resources/v1alpha1"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/metadata"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/space"

	"github.com/SAP/xp-clifford/cli/export"
	"github.com/SAP/xp-clifford/erratt"
	"github.com/SAP/xp-clifford/parsan"
	"github.com/SAP/xp-clifford/yaml"
	"github.com/cloudfoundry/go-cfclient/v3/client"
	"github.com/cloudfoundry/go-cfclient/v3/operation"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// convertDockerField converts Docker configuration from CF manifest to Crossplane DockerConfiguration.
// Generates a Secret for Docker credentials if username is provided. Password is set to "TODO" placeholder.
func convertDockerField(app *res, managedApp *v1alpha1.App, appManifest *operation.AppManifest, evHandler export.EventHandler) error {
	docker := appManifest.Docker

	if docker == nil {
		return erratt.New("invalid application manifest: missing docker",
			"app-name", app.GenerateK8sResourceName(),
			"app-manifest", appManifest)
	}

	managedApp.Spec.ForProvider.Docker = &v1alpha1.DockerConfiguration{
		Image: docker.Image,
	}
	if username := docker.Username; username != "" {
		secretNames := parsan.ParseAndSanitize(
			fmt.Sprintf("%s.docker-credentials", app.GenerateK8sResourceName()),
			parsan.RFC1035SubdomainRelaxed)
		if len(secretNames) == 0 {
			erra := erratt.New(
				"cannot sanitize docker credentials secret name",
				"app-name", app.GenerateK8sResourceName(),
			)
			evHandler.Warn(erra)
		} else {
			secretName := secretNames[0]
			evHandler.Resource(generateDockerCredentialSecret(secretName, username))
			managedApp.Spec.ForProvider.Docker.Credentials = &xpv2.SecretReference{
				Name: secretName,
			}
		}
	}
	return nil
}

// convertProcessConfiguration converts a single CF AppManifestProcess to Crossplane ProcessConfiguration.
// Handles all process fields including type, command, resources, and health check settings.
func convertProcessConfiguration(process *operation.AppManifestProcess) *v1alpha1.ProcessConfiguration {
	processConfig := &v1alpha1.ProcessConfiguration{
		Type:      (*string)(&process.Type),
		Instances: process.Instances,
		HealthCheckConfiguration: v1alpha1.HealthCheckConfiguration{
			HealthCheckType: (*string)(&process.HealthCheckType),
		},
	}
	if process.Command != "" {
		processConfig.Command = &process.Command
	}
	if process.DiskQuota != "" {
		processConfig.DiskQuota = &process.DiskQuota
	}
	if process.Memory != "" {
		processConfig.Memory = &process.Memory
	}
	if process.Timeout != 0 {
		processConfig.Timeout = &process.Timeout
	}
	if process.HealthCheckHTTPEndpoint != "" {
		processConfig.HealthCheckHTTPEndpoint = &process.HealthCheckHTTPEndpoint
	}
	if process.HealthCheckInterval != 0 {
		processConfig.HealthCheckInterval = &process.HealthCheckInterval
	}
	if process.HealthCheckInvocationTimeout != 0 {
		processConfig.HealthCheckInvocationTimeout = &process.HealthCheckInvocationTimeout
	}
	return processConfig
}

// convertProcessesField converts CF application processes to Crossplane ProcessConfiguration.
// Handles all process types including web and worker processes with health checks.
func convertProcessesField(managedApp *v1alpha1.App, appManifest *operation.AppManifest) {
	if appManifest.Processes == nil {
		return
	}
	if len(*appManifest.Processes) == 0 {
		return
	}

	managedApp.Spec.ForProvider.Processes = make([]v1alpha1.ProcessConfiguration, len(*appManifest.Processes))
	for i, process := range *appManifest.Processes {
		managedApp.Spec.ForProvider.Processes[i] = *convertProcessConfiguration(&process)
	}
}

// convertReadinessHealthCheckConfiguration converts readiness health check settings from CF manifest.
// Returns a ReadinessHealthCheckConfiguration with only the fields that are set in the manifest.
func convertReadinessHealthCheckConfiguration(appManifest *operation.AppManifest) *v1alpha1.ReadinessHealthCheckConfiguration {
	rhcConfig := &v1alpha1.ReadinessHealthCheckConfiguration{}
	if appManifest == nil {
		return rhcConfig
	}
	if appManifest.ReadinessHealthCheckType != "" {
		rhcConfig.ReadinessHealthCheckType = &appManifest.ReadinessHealthCheckType
	}
	if appManifest.ReadinessHealthCheckHttpEndpoint != "" {
		rhcConfig.ReadinessHealthCheckHTTPEndpoint = &appManifest.ReadinessHealthCheckHttpEndpoint
	}
	if appManifest.ReadinessHealthCheckInterval != 0 {
		rhcConfig.ReadinessHealthCheckInterval = &appManifest.ReadinessHealthCheckInterval
	}
	if appManifest.ReadinessHealthInvocationTimeout != 0 {
		rhcConfig.ReadinessHealthCheckInvocationTimeout = &appManifest.ReadinessHealthInvocationTimeout
	}
	return rhcConfig
}

// lifecycleDocker is the only app lifecycle type supported by the App resource.
const lifecycleDocker = "docker"

// convertAppResource converts a CF application to a Crossplane App resource with manifest data.
// Fetches the app manifest, converts Docker config and processes, and optionally resolves space references.
// Returns a ResourceWithComment containing the converted App and any warning comments.
// Apps with a non-docker lifecycle are still exported, with a comment explaining the limits.
func convertAppResource(ctx context.Context, cfClient *client.Client, app *res, evHandler export.EventHandler, resolveReferences bool) *yaml.ResourceWithComment {
	slog.Debug("converting app", "name", app.Name)

	managedApp := &v1alpha1.App{
		TypeMeta: metav1.TypeMeta{
			Kind:       v1alpha1.App_Kind,
			APIVersion: v1alpha1.CRDGroupVersion.String(),
		},
		ObjectMeta: metav1.ObjectMeta{
			Name: app.GenerateK8sResourceName(),
			Annotations: map[string]string{
				"crossplane.io/external-name": app.GetExternalName(),
			},
		},
		Spec: v1alpha1.AppSpec{
			ClusterManagedResourceSpec: xpv2.ClusterManagedResourceSpec{
				ManagementPolicies: []xpv2.ManagementAction{
					xpv2.ManagementActionObserve,
				},
			},
			ForProvider: v1alpha1.AppParameters{
				Name:      app.Name,
				Lifecycle: lifecycleDocker,
				SpaceReference: v1alpha1.SpaceReference{
					Space: &app.Relationships.Space.Data.GUID,
				},
				ResourceMetadata: v1alpha1.ResourceMetadata{
					Labels:      metadata.StripDefaultTags(app.Metadata.Labels),
					Annotations: metadata.StripDefaultTags(app.Metadata.Annotations),
				},
				// Buildpacks:                        []string{}, // not supported yet
				// Stack:                             new(string), // not supported yet
				// Path:                              new(string), // not supported yet
				// Routes:                            []v1alpha1.RouteConfiguration{}, // not supported yet
				// Services:                          []v1alpha1.ServiceBindingConfiguration{}, // not supported yet

				// Environment:                       &runtime.RawExtension{}, // not supported yetk
			},
		},
	}

	appWithComment := yaml.NewResourceWithComment(managedApp)
	appWithComment.CloneComment(app.ResourceWithComment)

	isDocker := app.Lifecycle.Type == lifecycleDocker
	if !isDocker {
		appWithComment.AddComment(fmt.Sprintf(
			"app uses the %q lifecycle: it can be adopted for drift detection and metadata/env updates, but not re-created or updated via docker image",
			app.Lifecycle.Type))
	}

	appManifest, err := getAppManifest(ctx, cfClient, app.GetID())
	if err != nil {
		erra := erratt.Errorf("cannot get app manifest: %w", err).With("app-name", app.GenerateK8sResourceName())
		evHandler.Warn(erra)
		appWithComment.AddComment(erra.Error())
	} else if appManifest != nil {
		slog.Debug("app manifest fetched", "app-manifest", appManifest, "app-name", app.GenerateK8sResourceName())

		if isDocker {
			err = convertDockerField(app, managedApp, appManifest, evHandler)
			if err != nil {
				evHandler.Warn(err)
				appWithComment.AddComment(err.Error())
			}
		}
		managedApp.Spec.ForProvider.NoRoute = appManifest.NoRoute
		managedApp.Spec.ForProvider.RandomRoute = appManifest.RandomRoute
		managedApp.Spec.ForProvider.DefaultRoute = appManifest.DefaultRoute
		convertProcessesField(managedApp, appManifest)
		managedApp.Spec.ForProvider.ReadinessHealthCheckConfiguration = *convertReadinessHealthCheckConfiguration(appManifest)
		managedApp.Spec.ForProvider.LogRateLimitPerSecond = &appManifest.LogRateLimitPerSecond
	}
	if resolveReferences {
		if err := space.ResolveReference(ctx, cfClient, &managedApp.Spec.ForProvider.SpaceReference); err != nil {
			erra := erratt.Errorf("cannot resolve space reference: %w", err).With("app-name", app.GenerateK8sResourceName())
			evHandler.Warn(erra)
		}
	}
	return appWithComment
}
