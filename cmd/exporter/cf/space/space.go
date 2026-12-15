package space

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/SAP/crossplane-provider-cloudfoundry/apis/resources/v1alpha1"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/org"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/resources"

	"github.com/SAP/xp-clifford/cli/configparam"
	"github.com/SAP/xp-clifford/cli/export"
	"github.com/SAP/xp-clifford/erratt"
	"github.com/SAP/xp-clifford/parsan"
	"github.com/SAP/xp-clifford/yaml"
	"github.com/cloudfoundry/go-cfclient/v3/client"
	"github.com/cloudfoundry/go-cfclient/v3/resource"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
)

const KindName = "space"

var (
	spaceCache resources.ResourceCache[*res]
	param      = configparam.StringSlice(KindName, "Cloud Foundry space GUID or regex expression for name.").
			WithFlagName(KindName)
)

func init() {
	resources.RegisterKind(space{})
}

// Reset clears the memoized space cache. Intended for tests.
func Reset() {
	spaceCache = nil
}

type res struct {
	*resource.Space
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

func (r *res) GenerateK8sResourceName() string {
	names := parsan.ParseAndSanitize(r.Name, parsan.RFC1035LowerSubdomain)
	if len(names) == 0 {
		r.AddComment(fmt.Sprintf("error sanitizing name: %s", r.Name))
		return r.Name
	}
	return names[0]
}

type space struct{}

var _ resources.Kind = space{}

func (s space) Param() configparam.ConfigParam {
	return param
}

func (s space) KindName() string {
	return param.GetName()
}

func (s space) Export(ctx context.Context, cfClient *client.Client, evHandler export.EventHandler, options resources.Options) error {
	spaces, err := Get(ctx, cfClient, options)
	if err != nil {
		return err
	}
	if spaces.Len() == 0 {
		evHandler.Warn(erratt.New("no space found", "spaces", param.Value()))
		return nil
	}
	for _, space := range spaces.All() {
		evHandler.Resource(convertSpaceResource(ctx, cfClient, space, evHandler, options.ResolveReferences))
	}
	return nil
}

// Get returns the spaces of the selected organizations that are selected by
// the user. Results are cached for subsequent calls.
func Get(ctx context.Context, cfClient *client.Client, options resources.Options) (resources.ResourceCache[*res], error) {
	if spaceCache != nil {
		return spaceCache, nil
	}
	orgs, err := org.Get(ctx, cfClient)
	if err != nil {
		return nil, err
	}

	cache := resources.NewResourceCache[*res]()
	// Without selected orgs there are no spaces to select. Listing
	// without an org filter would return every space visible to the user.
	if orgs.Len() > 0 {
		ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		listOptions := client.NewSpaceListOptions()
		listOptions.OrganizationGUIDs.Values = orgs.AllIDs()
		spaces, err := cfClient.Spaces.ListAll(ctx, listOptions)
		if err != nil {
			return nil, erratt.Errorf("cannot get spaces: %w", err)
		}
		for _, s := range spaces {
			cache.Set(&res{
				Space:               s,
				ResourceWithComment: yaml.NewResourceWithComment(nil),
			})
		}
	}

	if err := resources.SelectCache(ctx, cache, param, options); err != nil {
		return nil, err
	}
	slog.Debug("spaces selected", "spaces", cache.AllIDs())
	spaceCache = cache
	return spaceCache, nil
}

// GetK8sResourceNameByID returns the name of the exported Space resource
// with the given GUID. The spaces must already be selected, which is the
// case for every kind that refers to spaces.
func GetK8sResourceNameByID(ctx context.Context, cfClient *client.Client, id string) (string, error) {
	spaces, err := Get(ctx, cfClient, resources.Options{})
	if err != nil {
		return "", erratt.Errorf("cannot get spaces: %w", err)
	}
	space := spaces.Get(id)
	if space == nil {
		return "", erratt.New("space reference not found", "GUID", id)
	}
	return space.GenerateK8sResourceName(), nil
}

func ResolveReference(ctx context.Context, cfClient *client.Client, spaceRef *v1alpha1.SpaceReference) error {
	if spaceRef.Space == nil {
		panic("spaceRef.Space not set")
	}
	name, err := GetK8sResourceNameByID(ctx, cfClient, *spaceRef.Space)
	if err != nil {
		return err
	}
	spaceRef.SpaceRef = &xpv2.Reference{
		Name: name,
	}
	spaceRef.Space = nil
	return nil
}
