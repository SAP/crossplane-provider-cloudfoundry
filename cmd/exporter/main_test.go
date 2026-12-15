package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/SAP/xp-clifford/cli/configparam"
	"github.com/SAP/xp-clifford/cli/export"
	"github.com/cloudfoundry/go-cfclient/v3/client"
	xpresource "github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"

	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/org"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/resources"
)

// stubExportDependencies replaces the CF client and org selection, and
// restores the originals when the test ends.
func stubExportDependencies(t *testing.T, orgCount func() (int, error)) {
	t.Helper()
	viper.Reset()
	t.Cleanup(viper.Reset)

	originalNewCfClient := newCfClient
	originalGetSelectedOrgCount := getSelectedOrgCount
	originalSelectResourceKinds := selectResourceKinds
	originalResourceExportFn := resourceExportFn
	t.Cleanup(func() {
		newCfClient = originalNewCfClient
		getSelectedOrgCount = originalGetSelectedOrgCount
		selectResourceKinds = originalSelectResourceKinds
		resourceExportFn = originalResourceExportFn
	})

	newCfClient = func(context.Context) (*client.Client, error) {
		return nil, nil
	}
	getSelectedOrgCount = func(context.Context, *client.Client) (int, error) {
		return orgCount()
	}
}

func TestExportCmdSelectiveInteractiveExportSelectsOrgBeforeKindsAndChildResources(t *testing.T) {
	var operations []string
	stubExportDependencies(t, func() (int, error) {
		operations = append(operations, "org selection")
		return 1, nil
	})
	selectResourceKinds = func(context.Context) ([]string, error) {
		operations = append(operations, "kind selection")
		return []string{"test-kind"}, nil
	}
	resourceExportFn = func(kind string) func(context.Context, *client.Client, export.EventHandler, resources.Options) error {
		require.Equal(t, "test-kind", kind)
		return func(_ context.Context, _ *client.Client, _ export.EventHandler, options resources.Options) error {
			require.False(t, options.SelectAll)
			operations = append(operations, "child resource selection")
			return nil
		}
	}

	require.NoError(t, exportCmd(context.Background(), noopEventHandler{}))
	require.Equal(t, []string{"org selection", "kind selection", "child resource selection"}, operations)
}

func TestExportCmdSelectiveNonInteractiveExportUsesConfiguredKinds(t *testing.T) {
	stubExportDependencies(t, func() (int, error) { return 1, nil })
	selectResourceKinds = export.ResourceKindParam.ValueOrAsk
	viper.Set(export.ResourceKindParam.GetName(), []string{"test-kind"})

	var exportedKinds []string
	resourceExportFn = func(kind string) func(context.Context, *client.Client, export.EventHandler, resources.Options) error {
		return func(_ context.Context, _ *client.Client, _ export.EventHandler, options resources.Options) error {
			require.False(t, options.SelectAll)
			exportedKinds = append(exportedKinds, kind)
			return nil
		}
	}

	require.NoError(t, exportCmd(context.Background(), noopEventHandler{}))
	require.Equal(t, []string{"test-kind"}, exportedKinds)
}

func TestExportCmdContinuesAfterFailingKind(t *testing.T) {
	stubExportDependencies(t, func() (int, error) { return 1, nil })
	selectResourceKinds = func(context.Context) ([]string, error) {
		return []string{"failing-kind", "unknown-kind", "working-kind"}, nil
	}

	var exportedKinds []string
	resourceExportFn = func(kind string) func(context.Context, *client.Client, export.EventHandler, resources.Options) error {
		if kind == "unknown-kind" {
			return nil
		}
		return func(context.Context, *client.Client, export.EventHandler, resources.Options) error {
			exportedKinds = append(exportedKinds, kind)
			if kind == "failing-kind" {
				return errors.New("export failed")
			}
			return nil
		}
	}

	evHandler := &recordingEventHandler{}
	require.NoError(t, exportCmd(context.Background(), evHandler))
	require.Equal(t, []string{"failing-kind", "working-kind"}, exportedKinds)
	require.Len(t, evHandler.warnings, 2)
	require.ErrorContains(t, evHandler.warnings[0], "export failed")
	require.ErrorContains(t, evHandler.warnings[1], "unknown resource kind")
}

func TestExportCmdExportAllExportsEveryKind(t *testing.T) {
	stubExportDependencies(t, func() (int, error) { return 1, nil })
	viper.Set(allParam.GetName(), true)
	viper.Set(org.KindName, []string{"^my-org$"})
	selectResourceKinds = func(context.Context) ([]string, error) {
		return nil, errors.New("kind selector must not be invoked")
	}

	var exportedKinds []string
	resourceExportFn = func(kind string) func(context.Context, *client.Client, export.EventHandler, resources.Options) error {
		return func(_ context.Context, _ *client.Client, _ export.EventHandler, options resources.Options) error {
			require.True(t, options.SelectAll)
			exportedKinds = append(exportedKinds, kind)
			return nil
		}
	}

	require.NoError(t, exportCmd(context.Background(), noopEventHandler{}))
	require.Equal(t, resources.KindNames(), exportedKinds)
}

func TestExportCmdExportAllWithoutOrgFailsBeforeConnecting(t *testing.T) {
	stubExportDependencies(t, func() (int, error) {
		return 0, errors.New("org selection must not be invoked")
	})
	newCfClient = func(context.Context) (*client.Client, error) {
		return nil, errors.New("CF must not be contacted")
	}
	viper.Set(allParam.GetName(), true)

	err := exportCmd(context.Background(), noopEventHandler{})

	require.ErrorContains(t, err, "--all requires the org selector to be set")
}

func TestValidateExportAllOrgSelection(t *testing.T) {
	tests := []struct {
		name      string
		selectAll bool
		count     int
		wantErr   string
	}{
		{name: "allows one matching org", selectAll: true, count: 1},
		{name: "rejects no matching orgs", selectAll: true, count: 0, wantErr: "match exactly one org; matched 0"},
		{name: "rejects multiple matching orgs", selectAll: true, count: 2, wantErr: "match exactly one org; matched 2"},
		{name: "allows multiple matches for a selective export", selectAll: false, count: 2},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateExportAllOrgSelection(tt.selectAll, tt.count)
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}

			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}

func TestValidateExportAllOptions(t *testing.T) {
	t.Run("allows independent and org options", func(t *testing.T) {
		params := testConfigParams(map[string]bool{
			"organization":                 true,
			resolveRefencesParam.GetName(): true,
		})

		require.NoError(t, validateExportAllOptions(true, true, params))
	})

	t.Run("rejects a missing org selector", func(t *testing.T) {
		params := testConfigParams(map[string]bool{resolveRefencesParam.GetName(): true})

		require.ErrorContains(t, validateExportAllOptions(true, false, params), "--all requires the org selector to be set")
	})

	t.Run("allows a missing org selector when all is disabled", func(t *testing.T) {
		require.NoError(t, validateExportAllOptions(false, false, nil))
	})

	t.Run("allows selective resource selectors when all is disabled", func(t *testing.T) {
		params := testConfigParams(map[string]bool{
			export.ResourceKindParam.GetName(): true,
			"serviceinstance":                  true,
		})

		require.NoError(t, validateExportAllOptions(false, true, params))
	})

	t.Run("rejects kind selector", func(t *testing.T) {
		params := testConfigParams(map[string]bool{
			export.ResourceKindParam.GetName(): true,
		})

		require.ErrorContains(t, validateExportAllOptions(true, true, params), "--kind")
	})

	for _, kind := range resources.KindNames() {
		// organization is the export scope selector, not a kind filter,
		// so --all does not conflict with it.
		if kind == "organization" {
			continue
		}

		t.Run("rejects "+kind+" selector", func(t *testing.T) {
			params := testConfigParams(map[string]bool{kind: true})

			require.ErrorContains(t, validateExportAllOptions(true, true, params), "--"+kind)
		})
	}
}

func TestExportAllConflictFlagNameUsesFlagName(t *testing.T) {
	param := configparam.StringSlice("space", "space selector").WithFlagName("custom-space")

	flag, isSelector := exportAllConflictFlagName(param)

	require.True(t, isSelector)
	require.Equal(t, "--custom-space", flag)
}

func TestExportAllConfigurationAndFlagAreEquivalent(t *testing.T) {
	configSelection := exportAllSelectionFromConfig(t)
	flagSelection := exportAllSelectionFromFlag(t)

	require.Equal(t, configSelection, flagSelection)
	require.True(t, configSelection.SelectAll)
	require.Equal(t, []string{"first", "second"}, selectTestResources(t, configSelection))
	require.Equal(t, []string{"first", "second"}, selectTestResources(t, flagSelection))
}

func exportAllSelectionFromConfig(t *testing.T) resources.Options {
	t.Helper()
	viper.Reset()
	t.Cleanup(viper.Reset)

	command := &cobra.Command{}
	allParam.AttachToCommand(command)
	allParam.BindConfiguration(command)
	viper.SetConfigType("yaml")
	require.NoError(t, viper.ReadConfig(strings.NewReader("all: true\n")))

	return resources.Options{SelectAll: allParam.Value()}
}

func exportAllSelectionFromFlag(t *testing.T) resources.Options {
	t.Helper()
	viper.Reset()
	t.Cleanup(viper.Reset)

	command := &cobra.Command{}
	allParam.AttachToCommand(command)
	allParam.BindConfiguration(command)
	require.NoError(t, command.PersistentFlags().Set("all", "true"))

	return resources.Options{SelectAll: allParam.Value()}
}

func selectTestResources(t *testing.T, options resources.Options) []string {
	t.Helper()

	cache := resources.NewResourceCache[*testResource]()
	cache.Store(
		&testResource{id: "first", displayName: "First"},
		&testResource{id: "second", displayName: "Second"},
	)
	param := configparam.StringSlice("resource", "resource selector").
		WithPossibleValuesFn(func() ([]string, error) {
			return nil, errors.New("interactive selector must not be invoked")
		})

	require.NoError(t, resources.SelectCache(context.Background(), cache, param, options))
	return cache.AllIDs()
}

type noopEventHandler struct{}

func (noopEventHandler) Warn(error) {}

func (noopEventHandler) Resource(xpresource.Object) {}

func (noopEventHandler) Stop() {}

type recordingEventHandler struct {
	warnings []error
}

func (h *recordingEventHandler) Warn(err error) {
	h.warnings = append(h.warnings, err)
}

func (*recordingEventHandler) Resource(xpresource.Object) {}

func (*recordingEventHandler) Stop() {}

type testResource struct {
	id          string
	displayName string
}

func (r *testResource) GetID() string {
	return r.id
}

func (r *testResource) GetDisplayName() string {
	return r.displayName
}

func (*testResource) GetExternalName() string {
	return ""
}

func (*testResource) GenerateK8sResourceName() string {
	return ""
}

func testConfigParams(setParams map[string]bool) configparam.ParamList {
	params := make(configparam.ParamList, 0, len(setParams))
	for name, isSet := range setParams {
		params = append(params, testConfigParam{name: name, set: isSet})
	}
	return params
}

type testConfigParam struct {
	name string
	set  bool
}

func (p testConfigParam) GetName() string {
	return p.name
}

func (p testConfigParam) IsSet() bool {
	return p.set
}

func (testConfigParam) AttachToCommand(*cobra.Command) {}

func (testConfigParam) BindConfiguration(*cobra.Command) {}

// bindConfigFile binds the --all flag, the kind and org selectors, and
// reads a YAML config file, like xp-clifford does before running export.
func bindConfigFile(t *testing.T, configFile string) {
	t.Helper()
	viper.Reset()
	t.Cleanup(viper.Reset)

	command := &cobra.Command{}
	for _, param := range []configparam.ConfigParam{allParam, export.ResourceKindParam, org.Param()} {
		param.AttachToCommand(command)
		param.BindConfiguration(command)
	}
	viper.SetConfigType("yaml")
	require.NoError(t, viper.ReadConfig(strings.NewReader(configFile)))
	applyConfigFileAliases()
}

func TestExportAllRejectsKindsFromConfigFile(t *testing.T) {
	for _, key := range []string{"kind", export.ResourceKindParam.GetName()} {
		t.Run(key, func(t *testing.T) {
			bindConfigFile(t, "all: true\norganization:\n  - ^my-org$\n"+key+":\n  - app\n")

			params := configparam.ParamList{export.ResourceKindParam}
			err := validateExportAllOptions(allParam.Value(), org.IsSelectorSet(), params)

			require.ErrorContains(t, err, "--all cannot be combined with explicit resource selectors: --kind")
		})
	}
}

func TestKindConfigFileKeySelectsKinds(t *testing.T) {
	bindConfigFile(t, "kind:\n  - app\n  - space\n")

	require.True(t, export.ResourceKindParam.IsSet())
	require.Equal(t, []string{"app", "space"}, export.ResourceKindParam.Value())
}
