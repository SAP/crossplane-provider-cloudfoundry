package spacequota

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/org"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/resources"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/space"

	"github.com/SAP/xp-clifford/cli/configparam"
	"github.com/SAP/xp-clifford/cli/export"
	"github.com/SAP/xp-clifford/erratt"
	"github.com/SAP/xp-clifford/yaml"
	"github.com/cloudfoundry/go-cfclient/v3/client"
	"github.com/cloudfoundry/go-cfclient/v3/resource"
)

const KindName = "spacequota"

var (
	spaceQuotaCache resources.ResourceCache[*res]
	param           = configparam.StringSlice(KindName, "Cloud Foundry space quota GUID or regex expression for name.").
			WithFlagName(KindName)
)

func init() {
	resources.RegisterKind(spaceQuota{})
}

// Reset clears the memoized space quota cache. Intended for tests.
func Reset() {
	spaceQuotaCache = nil
}

type res struct {
	*resource.SpaceQuota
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

// GenerateK8sResourceName returns the name of the exported SpaceQuota
// resource in the format <name>.<GUID>. Space quota names are only unique
// within an organization, so the GUID keeps the names of the
// cluster-scoped resources unique.
func (r *res) GenerateK8sResourceName() string {
	name, err := resources.GenerateK8sResourceName(r.GUID, r.Name)
	if err != nil {
		r.AddComment(fmt.Sprintf("error sanitizing name: %s", r.Name))
	}
	return name
}

type spaceQuota struct{}

var _ resources.Kind = spaceQuota{}

func (s spaceQuota) Param() configparam.ConfigParam {
	return param
}

func (s spaceQuota) KindName() string {
	return param.GetName()
}

// Export fetches CF space quotas, converts them to Crossplane resources, and emits them via the event handler.
func (s spaceQuota) Export(ctx context.Context, cfClient *client.Client, evHandler export.EventHandler, options resources.Options) error {
	spaceQuotas, err := Get(ctx, cfClient, options)
	if err != nil {
		return err
	}
	if spaceQuotas.Len() == 0 {
		evHandler.Warn(erratt.New("no space quota found", "spacequotas", param.Value()))
		return nil
	}
	for _, sq := range spaceQuotas.All() {
		evHandler.Resource(convertSpaceQuotaResource(ctx, cfClient, sq, evHandler, options.ResolveReferences))
	}
	return nil
}

// Get returns the space quotas of the selected organizations that are
// either unassigned or assigned to at least one of the selected spaces,
// and that are selected by the user. Results are cached for subsequent
// calls.
func Get(ctx context.Context, cfClient *client.Client, options resources.Options) (resources.ResourceCache[*res], error) {
	if spaceQuotaCache != nil {
		return spaceQuotaCache, nil
	}
	orgs, err := org.Get(ctx, cfClient)
	if err != nil {
		return nil, err
	}
	spaces, err := space.Get(ctx, cfClient, options)
	if err != nil {
		return nil, err
	}

	cache := resources.NewResourceCache[*res]()
	// Without selected orgs there are no space quotas to select. Listing
	// without an org filter would return every space quota visible to the
	// user.
	if orgs.Len() > 0 {
		ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		listOptions := client.NewSpaceQuotaListOptions()
		listOptions.OrganizationGUIDs.Values = orgs.AllIDs()
		spaceQuotas, err := cfClient.SpaceQuotas.ListAll(ctx, listOptions)
		if err != nil {
			return nil, erratt.Errorf("cannot get space quotas: %w", err)
		}
		spaceGUIDs := spaces.AllIDs()
		for _, sq := range spaceQuotas {
			if !matchesSpaces(sq, spaceGUIDs) {
				continue
			}
			cache.Set(&res{
				SpaceQuota:          sq,
				ResourceWithComment: yaml.NewResourceWithComment(nil),
			})
		}
	}

	if err := resources.SelectCache(ctx, cache, param, options); err != nil {
		return nil, err
	}
	slog.Debug("space quotas selected", "spacequotas", cache.AllIDs())
	spaceQuotaCache = cache
	return spaceQuotaCache, nil
}

// matchesSpaces reports whether a space quota is unassigned or assigned
// to at least one of the given spaces.
func matchesSpaces(sq *resource.SpaceQuota, spaceGUIDs []string) bool {
	rel := sq.Relationships.Spaces
	if rel == nil || len(rel.Data) == 0 {
		return true
	}
	for _, sp := range rel.Data {
		if slices.Contains(spaceGUIDs, sp.GUID) {
			return true
		}
	}
	return false
}
