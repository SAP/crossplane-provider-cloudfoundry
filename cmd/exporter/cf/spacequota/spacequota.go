package spacequota

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"time"

	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/guidname"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/org"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/resources"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/space"

	"github.com/SAP/xp-clifford/cli/configparam"
	"github.com/SAP/xp-clifford/cli/export"
	"github.com/SAP/xp-clifford/erratt"
	"github.com/SAP/xp-clifford/mkcontainer"
	"github.com/SAP/xp-clifford/parsan"
	"github.com/SAP/xp-clifford/yaml"
	"github.com/cloudfoundry/go-cfclient/v3/client"
	"github.com/cloudfoundry/go-cfclient/v3/resource"
)

var (
	c     mkcontainer.TypedContainer[*res]
	param = configparam.StringSlice("spacequota", "Filter for Cloud Foundry space quotas").
		WithFlagName("spacequota")
)

func init() {
	resources.RegisterKind(spaceQuota{})
}

type res struct {
	*resource.SpaceQuota
	*yaml.ResourceWithComment
}

var (
	_ mkcontainer.ItemWithGUID = &res{}
	_ mkcontainer.ItemWithName = &res{}
)

func (r *res) GetGUID() string {
	return r.GUID
}

// GetName returns the sanitized name of the space quota suitable for Kubernetes resources.
// If sanitization fails, a warning comment is added to the resource.
func (r *res) GetName() string {
	names := parsan.ParseAndSanitize(r.Name, parsan.RFC1035LowerSubdomain)
	if len(names) == 0 {
		r.AddComment(fmt.Sprintf("error sanitizing name: %s", r.Name))
		return r.Name
	}
	return names[0]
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
func (s spaceQuota) Export(ctx context.Context, cfClient *client.Client, evHandler export.EventHandler, resolveReferences bool) error {
	spaceQuotas, err := Get(ctx, cfClient)
	if err != nil {
		return err
	}
	if spaceQuotas.IsEmpty() {
		evHandler.Warn(erratt.New("no space quota found", "spacequotas", param.Value()))
		return nil
	}
	for _, sq := range spaceQuotas.AllByGUIDs() {
		evHandler.Resource(convertSpaceQuotaResource(ctx, cfClient, sq, evHandler, resolveReferences))
	}
	return nil
}

// Get returns all CF space quotas assigned to the selected spaces that match
// the configured filter criteria. Results are cached for subsequent calls.
func Get(ctx context.Context, cfClient *client.Client) (mkcontainer.TypedContainer[*res], error) {
	if c != nil {
		return c, nil
	}
	orgs, err := org.Get(ctx, cfClient)
	if err != nil {
		return nil, err
	}
	spaces, err := space.Get(ctx, cfClient)
	if err != nil {
		return nil, err
	}
	param.WithPossibleValuesFn(getAllNamesFn(ctx, cfClient, orgs.GetGUIDs(), spaces.GetGUIDs()))

	selectedSpaceQuotas, err := param.ValueOrAsk(ctx)
	if err != nil {
		return nil, err
	}

	matcher, err := newMatcher(selectedSpaceQuotas)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	spaceQuotas, err := getAll(ctx, cfClient, orgs.GetGUIDs(), spaces.GetGUIDs(), matcher)
	if err != nil {
		return nil, erratt.Errorf("cannot get space quotas: %w", err)
	}
	c = mkcontainer.NewTyped[*res]()
	c.Store(spaceQuotas...)
	slog.Debug("space quotas collected", "spacequotas", c.GetNames())
	return c, nil
}

func getAllNamesFn(ctx context.Context, cfClient *client.Client, orgGuids, spaceGuids []string) func() ([]string, error) {
	return func() ([]string, error) {
		resources, err := getAll(ctx, cfClient, orgGuids, spaceGuids, &matcher{})
		if err != nil {
			return nil, err
		}
		names := make([]string, len(resources))
		for i, res := range resources {
			names[i] = guidname.NewName(res).String()
		}
		return names, nil
	}
}

// getAll retrieves the space quotas of the given orgs from the CF API and
// keeps those that are either unassigned or assigned to at least one of
// the given spaces. The result is filtered by the provided matcher.
func getAll(ctx context.Context, cfClient *client.Client, orgGuids, spaceGuids []string, m *matcher) ([]*res, error) {
	// orgGuids is empty only if the org filter matched no orgs. Listing
	// without an org filter would return every space quota visible to the
	// user, so return nothing instead.
	if len(orgGuids) == 0 {
		return nil, nil
	}

	listOptions := client.NewSpaceQuotaListOptions()
	listOptions.OrganizationGUIDs.Values = orgGuids
	spaceQuotas, err := cfClient.SpaceQuotas.ListAll(ctx, listOptions)
	if err != nil {
		return nil, err
	}
	return filter(spaceQuotas, spaceGuids, m), nil
}

func filter(spaceQuotas []*resource.SpaceQuota, spaceGuids []string, m *matcher) []*res {
	var results []*res
	for _, sq := range spaceQuotas {
		if matchesSpaces(sq, spaceGuids) && m.match(sq.GUID, sq.Name) {
			results = append(results, &res{
				ResourceWithComment: yaml.NewResourceWithComment(nil),
				SpaceQuota:          sq,
			})
		}
	}
	return results
}

type matcher struct {
	guids   []string
	nameRxs []*regexp.Regexp
}

// newMatcher parses the selected filter values. An empty list matches
// every space quota.
func newMatcher(selected []string) (*matcher, error) {
	m := &matcher{}
	for _, s := range selected {
		name, err := guidname.ParseName(s)
		if err != nil {
			return nil, err
		}
		rx, err := regexp.Compile(name.Name)
		if err != nil {
			return nil, erratt.Errorf("cannot compile name to regexp: %w", err).With("spaceQuotaName", name.Name)
		}
		m.guids = append(m.guids, name.GUID)
		m.nameRxs = append(m.nameRxs, rx)
	}
	return m, nil
}

// match reports whether a space quota matches any of the filter values.
// A value matches if its GUID equals the space quota GUID or its name
// regex matches the space quota name. Matching by GUID is needed because
// values picked interactively carry the sanitized name, which can differ
// from the CF name.
func (m *matcher) match(guid, name string) bool {
	if len(m.nameRxs) == 0 {
		return true
	}
	if slices.Contains(m.guids, guid) {
		return true
	}
	for _, rx := range m.nameRxs {
		if rx.MatchString(name) {
			return true
		}
	}
	return false
}

// matchesSpaces reports whether a space quota is unassigned or assigned
// to at least one of the given spaces.
func matchesSpaces(sq *resource.SpaceQuota, spaceGuids []string) bool {
	rel := sq.Relationships.Spaces
	if rel == nil || len(rel.Data) == 0 {
		return true
	}
	for _, sp := range rel.Data {
		if slices.Contains(spaceGuids, sp.GUID) {
			return true
		}
	}
	return false
}
