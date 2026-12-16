package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"

	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/config"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/org"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/resources"

	"github.com/SAP/xp-clifford/cli/configparam"
	"github.com/SAP/xp-clifford/cli/export"
	"github.com/SAP/xp-clifford/erratt"
	"github.com/cloudfoundry/go-cfclient/v3/client"
	"github.com/spf13/viper"
)

var (
	newCfClient = func(ctx context.Context) (*client.Client, error) {
		cfConfig, err := config.Get(ctx, useCfLoginMethod, apiUrlParam, usernameParam, passwordParam)
		if err != nil {
			return nil, err
		}
		slog.Debug("connecting to CF API", "apiURL", cfConfig.ApiURL("/"))
		return client.New(cfConfig)
	}
	getSelectedOrgCount = func(ctx context.Context, cfClient *client.Client) (int, error) {
		orgs, err := org.Get(ctx, cfClient)
		if err != nil {
			return 0, err
		}
		return orgs.Len(), nil
	}
	selectResourceKinds = export.ResourceKindParam.ValueOrAsk
	resourceExportFn    = resources.ExportFn
)

func exportCmd(ctx context.Context, evHandler export.EventHandler) error {
	defer evHandler.Stop()

	applyConfigFileAliases()
	if err := validateExportAllOptions(allParam.Value(), org.IsSelectorSet(), export.GetConfigParams()); err != nil {
		return erratt.Errorf("invalid export selection: %w", err)
	}

	cfClient, err := newCfClient(ctx)
	if err != nil {
		return err
	}

	// Select the source organizations before asking which resource kinds
	// to export. Organizations are the export entrypoint; the other
	// exporters reuse this cached selection.
	selectedOrgCount, err := getSelectedOrgCount(ctx, cfClient)
	if err != nil {
		return erratt.Errorf("cannot retrieve and select orgs: %w", err)
	}
	if err := validateExportAllOrgSelection(allParam.Value(), selectedOrgCount); err != nil {
		return erratt.Errorf("invalid export selection: %w", err)
	}

	// Determine which kinds the user would like to have exported.
	var selectedResources []string
	if allParam.Value() {
		selectedResources = resources.KindNames()
	} else {
		selectedResources, err = selectResourceKinds(ctx)
		if err != nil {
			return erratt.Errorf("cannot get the value for resource kind parameter: %w", err)
		}
	}
	slog.Debug("kinds selected", "kinds", selectedResources)

	// Export selected kinds.
	options := resources.Options{
		ResolveReferences: resolveRefencesParam.Value(),
		SelectAll:         allParam.Value(),
	}
	for _, kind := range selectedResources {
		if eFn := resourceExportFn(kind); eFn != nil {
			if err := eFn(ctx, cfClient, evHandler, options); err != nil {
				evHandler.Warn(erratt.Errorf("failed to call export function for kind: %w", err).With("kind", kind))
			}
		} else {
			evHandler.Warn(erratt.New("unknown resource kind", "kind", kind))
		}
	}
	return nil
}

// kindConfigFileKey is the documented config file key of the resource
// kind parameter. xp-clifford binds the parameter, the --kind flag and the
// KIND environment variable to the key "exported kinds" instead.
const kindConfigFileKey = "kind"

// applyConfigFileAliases maps the documented config file keys to the keys
// xp-clifford uses. It must run after the config file is read, because a
// Viper alias only moves values that are already loaded.
func applyConfigFileAliases() {
	viper.RegisterAlias(kindConfigFileKey, export.ResourceKindParam.GetName())
}

func validateExportAllOrgSelection(selectAll bool, selectedOrgCount int) error {
	if !selectAll || selectedOrgCount == 1 {
		return nil
	}

	return fmt.Errorf("--all requires the org selector to match exactly one org; matched %d", selectedOrgCount)
}

// validateExportAllOptions checks the configuration of an --all export
// before connecting to CF. --all must not prompt, so the org selector
// must be set, and no other resource selector may be set.
func validateExportAllOptions(selectAll, orgSet bool, configParams configparam.ParamList) error {
	if !selectAll {
		return nil
	}

	var conflicts []string
	for _, param := range configParams {
		flagName, isResourceSelector := exportAllConflictFlagName(param)
		if !isResourceSelector {
			continue
		}

		presenceAwareParam, ok := param.(interface{ IsSet() bool })
		if !ok {
			return fmt.Errorf("cannot determine whether configuration parameter %q was set", param.GetName())
		}
		if presenceAwareParam.IsSet() {
			conflicts = append(conflicts, flagName)
		}
	}
	if len(conflicts) > 0 {
		sort.Strings(conflicts)
		return fmt.Errorf("--all cannot be combined with explicit resource selectors: %s", strings.Join(conflicts, ", "))
	}
	if !orgSet {
		return errors.New("--all requires the org selector to be set, e.g. --org '^my-org$'")
	}
	return nil
}

func exportAllConflictFlagName(param configparam.ConfigParam) (string, bool) {
	if param.GetName() == export.ResourceKindParam.GetName() {
		return "--kind", true
	}
	for _, kind := range resources.KindNames() {
		// The org selector identifies the export scope (the source org)
		// for an export-all operation; it does not filter which kinds
		// are exported.
		if kind == param.GetName() && kind != org.KindName {
			return "--" + flagName(param), true
		}
	}
	return "", false
}

// flagName returns the CLI flag name of a configuration parameter, which
// can differ from its name, e.g. the organization selector uses --org.
func flagName(param configparam.ConfigParam) string {
	if p, ok := param.(*configparam.StringSliceParam); ok {
		return p.FlagName
	}
	return param.GetName()
}
