package domain

import (
	"context"
	"fmt"
	"time"

	"github.com/SAP/xp-clifford/cli/configparam"
	"github.com/SAP/xp-clifford/cli/export"
	"github.com/SAP/xp-clifford/erratt"
	"github.com/SAP/xp-clifford/yaml"
	"github.com/cloudfoundry/go-cfclient/v3/client"
	"github.com/cloudfoundry/go-cfclient/v3/resource"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"

	"github.com/SAP/crossplane-provider-cloudfoundry/apis/resources/v1alpha1"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/org"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/resources"
)

const KindName = "domain"

var (
	domainCache resources.ResourceCache[*res]
	param       = configparam.StringSlice(KindName, "Cloud Foundry domain GUID or regex expression for name.").
			WithFlagName(KindName)
)

func init() {
	resources.RegisterKind(domain{})
}

// Reset clears the memoized domain cache. Intended for tests.
func Reset() {
	domainCache = nil
}

type res struct {
	*resource.Domain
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

// GenerateK8sResourceName returns the name of the exported Domain
// resource in the format <guid>. Domain names are unique in
// Cloud Foundry, so no GUID suffix is needed.
func (r *res) GenerateK8sResourceName() string {
	name, err := resources.GenerateK8sResourceName("", r.Name)
	if err != nil {
		r.AddComment(fmt.Sprintf("error sanitizing name: %s", r.Name))
	}
	return name
}

type domain struct{}

var _ resources.Kind = domain{}

func (d domain) Param() configparam.ConfigParam {
	return param
}

func (d domain) KindName() string {
	return param.GetName()
}

// Export fetches CF domains, converts them to Crossplane resources, and emits them via the event handler.
func (d domain) Export(ctx context.Context, cfClient *client.Client, evHandler export.EventHandler, options resources.Options) error {
	domains, err := Get(ctx, cfClient, options)
	if err != nil {
		return err
	}
	if domains.Len() == 0 {
		evHandler.Warn(erratt.New("no domains found", "domains", param.Value()))
		return nil
	}
	for _, d := range domains.All() {
		evHandler.Resource(convertDomain(ctx, cfClient, d, evHandler, options.ResolveReferences))
	}
	return nil
}

// Get returns the domains selected by the user from the shared domains
// and the domains owned by the selected organizations. Results are
// cached for subsequent calls.
func Get(ctx context.Context, cfClient *client.Client, options resources.Options) (resources.ResourceCache[*res], error) {
	if domainCache != nil {
		return domainCache, nil
	}
	orgs, err := org.Get(ctx, cfClient)
	if err != nil {
		return nil, err
	}

	// The organization_guids filter only matches the owning org, which
	// excludes shared domains. List without it and filter locally.
	listCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	domains, err := cfClient.Domains.ListAll(listCtx, client.NewDomainListOptions())
	if err != nil {
		return nil, erratt.Errorf("cannot get domains: %w", err)
	}

	cache := resources.NewResourceCache[*res]()
	for _, d := range domains {
		r := &res{
			Domain:              d,
			ResourceWithComment: yaml.NewResourceWithComment(nil),
		}
		if orgGUID := owningOrgGUID(r); orgGUID != "" && orgs.Get(orgGUID) == nil {
			continue
		}
		cache.Set(r)
	}

	if err := resources.SelectCache(ctx, cache, param, options); err != nil {
		return nil, err
	}
	domainCache = cache
	return domainCache, nil
}

// GetK8sResourceNameByID returns the exported Domain name for a CF GUID.
func GetK8sResourceNameByID(ctx context.Context, cfClient *client.Client, id string) (string, error) {
	// Reference resolution must not prompt for domain selection.
	domains, err := Get(ctx, cfClient, resources.Options{SelectAll: true})
	if err != nil {
		return "", erratt.Errorf("cannot get domains: %w", err)
	}
	d := domains.Get(id)
	if d == nil {
		return "", erratt.New("domain reference not found", "GUID", id)
	}
	return d.GenerateK8sResourceName(), nil
}

// ResolveReference replaces a domain GUID with an exported CR reference.
func ResolveReference(ctx context.Context, cfClient *client.Client, domainRef *v1alpha1.DomainReference) error {
	if domainRef.Domain == nil {
		panic("domainRef.Domain not set")
	}
	name, err := GetK8sResourceNameByID(ctx, cfClient, *domainRef.Domain)
	if err != nil {
		return err
	}
	domainRef.DomainRef = &xpv2.Reference{Name: name}
	domainRef.Domain = nil
	return nil
}
