// Package servicecredentialbinding implements Cloud Foundry Service
// Credential Binding export functionality.
package servicecredentialbinding

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/resources"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/serviceinstance"

	"github.com/SAP/xp-clifford/cli/configparam"
	"github.com/SAP/xp-clifford/cli/export"
	"github.com/SAP/xp-clifford/erratt"
	"github.com/SAP/xp-clifford/yaml"
	"github.com/cloudfoundry/go-cfclient/v3/client"
	"github.com/cloudfoundry/go-cfclient/v3/resource"
)

const KindName = "servicecredentialbinding"

const (
	typeApp = "app"
	typeKey = "key"
)

var (
	bindingCache resources.ResourceCache[*res]
	param        = configparam.StringSlice(KindName, "Cloud Foundry service credential binding GUID or regex expression for name.").
			WithFlagName(KindName)
)

func init() {
	resources.RegisterKind(serviceCredentialBinding{})
}

// Reset clears the memoized service credential binding cache. Intended for tests.
func Reset() {
	bindingCache = nil
}

// res wraps a Cloud Foundry Service Credential Binding with the bound app,
// if any, and comment metadata for YAML export.
type res struct {
	*resource.ServiceCredentialBinding
	// app is the bound app of an app binding, nil for a key binding.
	app *resource.App
	*yaml.ResourceWithComment
}

var _ resources.CfResource = &res{}

func (r *res) GetID() string {
	return r.GUID
}

// GetDisplayName returns the name of the binding. App bindings often have no
// name, so the name of the bound app is returned instead.
func (r *res) GetDisplayName() string {
	if r.Name != nil && *r.Name != "" {
		return *r.Name
	}
	if r.app != nil {
		return r.app.Name
	}
	return r.Type
}

func (r *res) GetExternalName() string {
	return r.GUID
}

// GenerateK8sResourceName returns the name of the exported
// ServiceCredentialBinding resource in the format <name>.<GUID>. Binding
// names are only unique within a service instance, so the GUID keeps the
// names of the cluster-scoped resources unique.
func (r *res) GenerateK8sResourceName() string {
	name, err := resources.GenerateK8sResourceName(r.GUID, r.GetDisplayName())
	if err != nil {
		r.AddComment(fmt.Sprintf("error sanitizing name: %s", r.GetDisplayName()))
	}
	return name
}

type serviceCredentialBinding struct{}

var _ resources.Kind = serviceCredentialBinding{}

func (scb serviceCredentialBinding) Param() configparam.ConfigParam {
	return param
}

func (scb serviceCredentialBinding) KindName() string {
	return param.GetName()
}

func (scb serviceCredentialBinding) Export(ctx context.Context, cfClient *client.Client, evHandler export.EventHandler, options resources.Options) error {
	bindings, err := Get(ctx, cfClient, options)
	if err != nil {
		return err
	}
	if bindings.Len() == 0 {
		evHandler.Warn(erratt.New("no servicecredentialbinding found", "servicecredentialbindings", param.Value()))
		return nil
	}
	for _, binding := range bindings.All() {
		slog.Debug("exporting servicecredentialbinding", "name", binding.GetDisplayName())
		evHandler.Resource(convertServiceCredentialBindingResource(ctx, cfClient, binding, evHandler, options.ResolveReferences))
	}
	return nil
}

// Get returns the service credential bindings of the selected service
// instances that are selected by the user. Results are cached for
// subsequent calls.
func Get(ctx context.Context, cfClient *client.Client, options resources.Options) (resources.ResourceCache[*res], error) {
	if bindingCache != nil {
		return bindingCache, nil
	}
	serviceInstances, err := serviceinstance.Get(ctx, cfClient, options)
	if err != nil {
		return nil, err
	}

	cache := resources.NewResourceCache[*res]()
	// Without selected service instances there are no bindings to select.
	// Listing without a service instance filter would return every binding
	// visible to the user.
	if serviceInstances.Len() > 0 {
		ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		listOptions := client.NewServiceCredentialBindingListOptions()
		listOptions.ServiceInstanceGUIDs.Values = serviceInstances.AllIDs()
		bindings, apps, err := cfClient.ServiceCredentialBindings.ListIncludeAppsAll(ctx, listOptions)
		if err != nil {
			return nil, erratt.Errorf("cannot get service credential bindings: %w", err)
		}
		appsByGUID := make(map[string]*resource.App, len(apps))
		for _, a := range apps {
			appsByGUID[a.GUID] = a
		}
		for _, b := range bindings {
			cache.Set(&res{
				ServiceCredentialBinding: b,
				app:                      appsByGUID[appGUID(b)],
				ResourceWithComment:      yaml.NewResourceWithComment(nil),
			})
		}
	}

	if err := resources.SelectCache(ctx, cache, param, options); err != nil {
		return nil, err
	}
	slog.Debug("servicecredentialbindings selected", "servicecredentialbindings", cache.AllIDs())
	bindingCache = cache
	return bindingCache, nil
}

// appGUID returns the GUID of the bound app, or an empty string for a key
// binding.
func appGUID(b *resource.ServiceCredentialBinding) string {
	if b.Relationships.App == nil || b.Relationships.App.Data == nil {
		return ""
	}
	return b.Relationships.App.Data.GUID
}
