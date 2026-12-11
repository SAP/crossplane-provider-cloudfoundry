package resources

import (
	"context"

	"github.com/SAP/xp-clifford/cli/configparam"
	"github.com/SAP/xp-clifford/erratt"
)

// Options controls resource selection and export behavior.
type Options struct {
	ResolveReferences bool
	SelectAll         bool
}

// SelectCache applies a resource selector to cache. When SelectAll is enabled,
// the cache is retained unchanged and no interactive selection is requested.
func SelectCache[T CfResource](ctx context.Context, cache ResourceCache[T], param *configparam.StringSliceParam, options Options) error {
	if options.SelectAll {
		return nil
	}

	widgetValues := cache.ValuesForSelection()
	param.WithPossibleValuesFn(func() ([]string, error) {
		return widgetValues.Values(), nil
	})

	selectedValues, err := param.ValueOrAsk(ctx)
	if err != nil {
		return erratt.Errorf("cannot get parameter value: %w", err).With("parameter", param.GetName())
	}

	cache.KeepSelectedOnly(selectedValues)
	return nil
}
