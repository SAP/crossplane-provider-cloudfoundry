package org

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/SAP/crossplane-provider-cloudfoundry/apis/resources/v1alpha1"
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

const KindName = "organization"

var (
	orgCache resources.ResourceCache[*res]
	param    = configparam.StringSlice(KindName, "Cloud Foundry organization GUID or regex expression for name.").
			WithFlagName("org")
)

func init() {
	resources.RegisterKind(org{})
}

// Reset clears the memoized org cache. Intended for tests.
func Reset() {
	orgCache = nil
}

// IsSelectorSet reports whether the org selector is configured, so that
// the orgs can be selected without prompting.
func IsSelectorSet() bool {
	return param.IsSet()
}

// Param returns the org selector. Intended for tests.
func Param() *configparam.StringSliceParam {
	return param
}

type res struct {
	*resource.Organization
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

type org struct{}

var _ resources.Kind = org{}

func (o org) Param() configparam.ConfigParam {
	return param
}

func (o org) KindName() string {
	return param.GetName()
}

func (o org) Export(ctx context.Context, cfClient *client.Client, evHandler export.EventHandler, _ resources.Options) error {
	orgs, err := Get(ctx, cfClient)
	if err != nil {
		return err
	}
	if orgs.Len() == 0 {
		evHandler.Warn(erratt.New("no orgs found", "orgs", param.Value()))
		return nil
	}
	for _, org := range orgs.All() {
		evHandler.Resource(convertOrgResource(org))
	}
	return nil
}

// Get returns the organizations selected by the user. Organizations are
// the export entrypoint: they are always selected, even when exporting
// with --all. Results are cached for subsequent calls.
func Get(ctx context.Context, cfClient *client.Client) (resources.ResourceCache[*res], error) {
	if orgCache != nil {
		return orgCache, nil
	}

	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	orgs, err := cfClient.Organizations.ListAll(ctx, client.NewOrganizationListOptions())
	if err != nil {
		return nil, erratt.Errorf("cannot get orgs: %w", err)
	}

	cache := resources.NewResourceCache[*res]()
	for _, o := range orgs {
		cache.Set(&res{
			Organization:        o,
			ResourceWithComment: yaml.NewResourceWithComment(nil),
		})
	}

	if err := resources.SelectCache(ctx, cache, param, resources.Options{}); err != nil {
		return nil, err
	}
	slog.Debug("orgs selected", "orgs", cache.AllIDs())
	orgCache = cache
	return orgCache, nil
}

// GetK8sResourceNameByID returns the name of the exported Organization
// resource with the given GUID.
func GetK8sResourceNameByID(ctx context.Context, cfClient *client.Client, id string) (string, error) {
	orgs, err := Get(ctx, cfClient)
	if err != nil {
		return "", erratt.Errorf("cannot get orgs: %w", err)
	}
	org := orgs.Get(id)
	if org == nil {
		return "", erratt.New("org reference not found", "GUID", id)
	}
	return org.GenerateK8sResourceName(), nil
}

func ResolveReference(ctx context.Context, cfClient *client.Client, orgRef *v1alpha1.OrgReference) error {
	if orgRef.Org == nil {
		panic("orgRef.Org not set")
	}
	name, err := GetK8sResourceNameByID(ctx, cfClient, *orgRef.Org)
	if err != nil {
		return err
	}
	orgRef.OrgRef = &xpv2.Reference{
		Name: name,
	}
	orgRef.Org = nil
	return nil
}
