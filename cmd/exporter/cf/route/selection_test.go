package route

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/resources"
)

func TestSelectionCachePreservesStandardSelectionSemantics(t *testing.T) {
	for _, tt := range []struct {
		name     string
		selected []string
		want     []string
	}{
		{name: "GUID takes precedence over host regex", selected: []string{"route-1"}, want: []string{"route-1"}},
		{name: "display value takes precedence over host regex", selected: []string{"app.example.com - [route-1]"}, want: []string{"route-1"}},
		{name: "host regex is anchored", selected: []string{"app"}},
		{name: "host regex matches", selected: []string{"app-.*"}, want: []string{"route-1"}},
		{name: "empty selection"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cache := resources.NewResourceCache[*res]()
			first := newRoute()
			first.GUID, first.Host, first.URL = "route-1", "app-one", "app.example.com"
			second := newRoute()
			second.GUID, second.Host, second.URL = "route-2", "route-1", "other.example.com"
			third := newRoute()
			third.GUID, third.Host, third.URL = "route-3", "app.example.com - [route-1]", "third.example.com"
			cache.Store(first, second, third)

			selectionCache{cache}.KeepSelectedOnly(tt.selected)

			require.ElementsMatch(t, tt.want, cache.AllIDs())
		})
	}
}
