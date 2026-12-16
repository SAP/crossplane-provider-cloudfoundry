package orgquota

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/org"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/resources"

	"github.com/SAP/xp-clifford/cli/configparam"
	"github.com/SAP/xp-clifford/cli/export"
	"github.com/SAP/xp-clifford/erratt"
	"github.com/SAP/xp-clifford/yaml"
	"github.com/cloudfoundry/go-cfclient/v3/client"
	"github.com/cloudfoundry/go-cfclient/v3/resource"
)

const KindName = "orgquota"

var (
	orgQuotaCache resources.ResourceCache[*res]
	param         = configparam.StringSlice(KindName, "Cloud Foundry org quota GUID or regex expression for name.").
			WithFlagName(KindName)
)

func init() {
	resources.RegisterKind(orgQuota{})
}

// Reset clears the memoized org quota cache. Intended for tests.
func Reset() {
	orgQuotaCache = nil
}

type res struct {
	*resource.OrganizationQuota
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

// GenerateK8sResourceName returns the name of the exported OrgQuota
// resource in the format <name>.<GUID>. Org quota names are unique in
// Cloud Foundry, but they are often longer than a DNS label, for example
// <global-account-GUID>-t-<subaccount-GUID>, so sanitization truncates
// them. The GUID keeps the names unique.
func (r *res) GenerateK8sResourceName() string {
	name, err := resources.GenerateK8sResourceName(r.GUID, r.Name)
	if err != nil {
		r.AddComment(fmt.Sprintf("error sanitizing name: %s", r.Name))
	}
	return name
}

type orgQuota struct{}

var _ resources.Kind = orgQuota{}

func (o orgQuota) Param() configparam.ConfigParam {
	return param
}

func (o orgQuota) KindName() string {
	return param.GetName()
}

// Export fetches CF org quotas, converts them to Crossplane resources, and emits them via the event handler.
func (o orgQuota) Export(ctx context.Context, cfClient *client.Client, evHandler export.EventHandler, options resources.Options) error {
	orgQuotas, err := Get(ctx, cfClient, options)
	if err != nil {
		return err
	}
	if orgQuotas.Len() == 0 {
		evHandler.Warn(erratt.New("no org quota found", "orgquotas", param.Value()))
		return nil
	}
	for _, oq := range orgQuotas.All() {
		evHandler.Resource(convertOrgQuotaResource(oq))
	}
	return nil
}

// Get returns the org quotas assigned to the selected organizations that
// are selected by the user. Results are cached for subsequent calls.
func Get(ctx context.Context, cfClient *client.Client, options resources.Options) (resources.ResourceCache[*res], error) {
	if orgQuotaCache != nil {
		return orgQuotaCache, nil
	}
	orgs, err := org.Get(ctx, cfClient)
	if err != nil {
		return nil, err
	}

	cache := resources.NewResourceCache[*res]()
	// Without selected orgs there are no org quotas to select. Listing
	// without an org filter would return every org quota of the
	// platform, which can be tens of thousands.
	if orgs.Len() > 0 {
		ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		listOptions := client.NewOrganizationQuotaListOptions()
		listOptions.OrganizationGUIDs.Values = orgs.AllIDs()
		orgQuotas, err := cfClient.OrganizationQuotas.ListAll(ctx, listOptions)
		if err != nil {
			return nil, erratt.Errorf("cannot get org quotas: %w", err)
		}
		for _, oq := range orgQuotas {
			cache.Set(&res{
				OrganizationQuota:   oq,
				ResourceWithComment: yaml.NewResourceWithComment(nil),
			})
		}
	}

	if err := resources.SelectCache(ctx, cache, param, options); err != nil {
		return nil, err
	}
	slog.Debug("org quotas selected", "orgquotas", cache.AllIDs())
	orgQuotaCache = cache
	return orgQuotaCache, nil
}
