package serviceinstance

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/SAP/crossplane-provider-cloudfoundry/apis/resources/v1alpha1"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/resources"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/space"

	"github.com/SAP/xp-clifford/cli/configparam"
	"github.com/SAP/xp-clifford/cli/export"
	"github.com/SAP/xp-clifford/erratt"
	"github.com/SAP/xp-clifford/yaml"
	"github.com/cloudfoundry/go-cfclient/v3/client"
	"github.com/cloudfoundry/go-cfclient/v3/resource"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
)

const KindName = "serviceinstance"

var (
	instanceCache resources.ResourceCache[*res]
	param         = configparam.StringSlice(KindName, "Cloud Foundry service instance GUID or regex expression for name.").
			WithFlagName(KindName)
)

func init() {
	resources.RegisterKind(serviceinstance{})
}

// Reset clears the memoized service instance cache. Intended for tests.
func Reset() {
	instanceCache = nil
}

type res struct {
	*resource.ServiceInstance
	*yaml.ResourceWithComment
}

var _ resources.CfResource = &res{}

func (r *res) GetID() string {
	return r.GUID
}

func (r *res) GetDisplayName() string {
	return r.Name
}

func (r *res) GetExternalName() string {
	return r.GUID
}

// GenerateK8sResourceName returns the name of the exported ServiceInstance
// resource in the format <name>.<GUID>. Service instance names are only
// unique within a space, so the GUID keeps the names of the cluster-scoped
// resources unique.
func (r *res) GenerateK8sResourceName() string {
	name, err := resources.GenerateK8sResourceName(r.GUID, r.Name)
	if err != nil {
		r.AddComment(fmt.Sprintf("error sanitizing name: %s", r.Name))
	}
	return name
}

type serviceinstance struct{}

var _ resources.Kind = serviceinstance{}

func (si serviceinstance) Param() configparam.ConfigParam {
	return param
}

func (si serviceinstance) KindName() string {
	return param.GetName()
}

func (si serviceinstance) Export(ctx context.Context, cfClient *client.Client, evHandler export.EventHandler, options resources.Options) error {
	serviceInstances, err := Get(ctx, cfClient, options)
	if err != nil {
		return err
	}
	if serviceInstances.Len() == 0 {
		evHandler.Warn(erratt.New("no serviceinstance found", "serviceinstances", param.Value()))
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	for _, sInstance := range serviceInstances.All() {
		slog.Debug("exporting serviceinstance", "name", sInstance.Name)
		evHandler.Resource(convertServiceInstanceResource(ctx, cfClient, sInstance, evHandler, options.ResolveReferences))
	}
	return nil
}

// Get returns the service instances in the selected spaces that are selected
// by the user. Results are cached for subsequent calls.
func Get(ctx context.Context, cfClient *client.Client, options resources.Options) (resources.ResourceCache[*res], error) {
	if instanceCache != nil {
		return instanceCache, nil
	}
	spaces, err := space.Get(ctx, cfClient, options)
	if err != nil {
		return nil, err
	}

	cache := resources.NewResourceCache[*res]()
	// Without selected spaces there are no service instances to select.
	// Listing without a space filter would return every service instance
	// visible to the user.
	if spaces.Len() > 0 {
		ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		listOptions := client.NewServiceInstanceListOptions()
		listOptions.SpaceGUIDs.Values = spaces.AllIDs()
		serviceInstances, err := cfClient.ServiceInstances.ListAll(ctx, listOptions)
		if err != nil {
			return nil, erratt.Errorf("cannot get service instances: %w", err)
		}
		for _, si := range serviceInstances {
			cache.Set(&res{
				ServiceInstance:     si,
				ResourceWithComment: yaml.NewResourceWithComment(nil),
			})
		}
	}

	if err := resources.SelectCache(ctx, cache, param, options); err != nil {
		return nil, err
	}
	slog.Debug("serviceinstances selected", "serviceinstances", cache.AllIDs())
	instanceCache = cache
	return instanceCache, nil
}

// GetK8sResourceNameByID returns the exported ServiceInstance name for a CF GUID.
func GetK8sResourceNameByID(ctx context.Context, cfClient *client.Client, id string) (string, error) {
	// Reference resolution must not prompt for service instance selection.
	instances, err := Get(ctx, cfClient, resources.Options{SelectAll: true})
	if err != nil {
		return "", erratt.Errorf("cannot get service instances: %w", err)
	}
	si := instances.Get(id)
	if si == nil {
		return "", erratt.New("service instance reference not found", "GUID", id)
	}
	return si.GenerateK8sResourceName(), nil
}

// ResolveReference replaces a service instance GUID with an exported CR reference.
func ResolveReference(ctx context.Context, cfClient *client.Client, siRef *v1alpha1.ServiceInstanceReference) error {
	if siRef.ServiceInstance == "" {
		panic("siRef.ServiceInstance not set")
	}
	name, err := GetK8sResourceNameByID(ctx, cfClient, siRef.ServiceInstance)
	if err != nil {
		return err
	}
	siRef.ServiceInstanceRef = &xpv2.Reference{Name: name}
	siRef.ServiceInstance = ""
	return nil
}
