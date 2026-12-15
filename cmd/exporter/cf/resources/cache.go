package resources

import (
	"fmt"
	"iter"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"sync"
)

// ResourceCache stores Cloud Foundry resources by ID to avoid repeated
// API calls, and applies the user's selection to them.
type ResourceCache[T CfResource] interface {
	Set(resource T)
	Get(id string) T
	Len() int
	Store(resources ...T)
	All() iter.Seq2[string, T]
	AllIDs() []string
	ValuesForSelection() *DisplayValues
	KeepSelectedOnly(selectedValues []string)
	Copy() ResourceCache[T]
}

type resourceCache[T CfResource] struct {
	mu sync.RWMutex

	// Cloud Foundry resources keyed by ID.
	resources map[string]T
}

func NewResourceCache[T CfResource]() ResourceCache[T] {
	return &resourceCache[T]{
		resources: make(map[string]T),
	}
}

func (c *resourceCache[T]) Set(value T) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.resources[value.GetID()] = value
}

func (c *resourceCache[T]) Get(key string) T {
	c.mu.RLock()
	defer c.mu.RUnlock()

	return c.resources[key]
}

func (c *resourceCache[T]) Len() int {
	c.mu.RLock()
	defer c.mu.RUnlock()

	return len(c.resources)
}

func (c *resourceCache[T]) Store(resources ...T) {
	c.mu.Lock()
	defer c.mu.Unlock()

	for _, resource := range resources {
		c.resources[resource.GetID()] = resource
	}
}

// All iterates over a snapshot of the cached resources ordered by ID,
// so that the export output is deterministic.
func (c *resourceCache[T]) All() iter.Seq2[string, T] {
	c.mu.RLock()
	snapshot := maps.Clone(c.resources)
	c.mu.RUnlock()

	ids := slices.Sorted(maps.Keys(snapshot))
	return func(yield func(string, T) bool) {
		for _, id := range ids {
			if !yield(id, snapshot[id]) {
				return
			}
		}
	}
}

func (c *resourceCache[T]) AllIDs() []string {
	c.mu.RLock()
	defer c.mu.RUnlock()

	return slices.Sorted(maps.Keys(c.resources))
}

func (c *resourceCache[T]) ValuesForSelection() *DisplayValues {
	c.mu.RLock()
	defer c.mu.RUnlock()

	values := NewDisplayValues()
	for _, r := range c.resources {
		values.Set(fmt.Sprintf("%s - [%s]", r.GetDisplayName(), r.GetID()), r.GetID())
	}
	return values
}

// KeepSelectedOnly keeps only resources that match the values selected by the user.
// The selected values can be either display values offered for interactive selection,
// resource IDs, or regular expressions that must match the whole display name.
// An empty selection keeps nothing.
func (c *resourceCache[T]) KeepSelectedOnly(selectedValues []string) {
	displayValues := c.ValuesForSelection()

	c.mu.Lock()
	defer c.mu.Unlock()

	// Prepare set of resource IDs to keep.
	// Also, if a selected value is neither a display value nor a resource ID, compile regexes for name matching.
	var nameRxs []*regexp.Regexp
	keepSet := make(map[string]bool)
	for _, v := range selectedValues {
		if resourceID, ok := displayValues.values[v]; ok {
			// Selected by display value.
			keepSet[resourceID] = true
		} else if _, ok := c.resources[v]; ok {
			// Selected by resource ID.
			keepSet[v] = true
		} else if rx, err := regexp.Compile("^(?:" + v + ")$"); err == nil {
			nameRxs = append(nameRxs, rx)
		} else {
			slog.Warn("ignoring invalid selector regex", "value", v, "error", err)
		}
	}

	// Match resources by name regexes, if any.
	for _, rx := range nameRxs {
		for key := range c.resources {
			if rx.MatchString(c.resources[key].GetDisplayName()) {
				keepSet[key] = true
			}
		}
	}

	// Remove resources not in the keep set.
	for key := range c.resources {
		if !keepSet[key] {
			delete(c.resources, key)
		}
	}
}

// Copy creates a shallow copy of the cache. Note that the resources in the new cache will still reference
// the same underlying objects as in the original cache, so changes to the resources themselves will affect both caches.
func (c *resourceCache[T]) Copy() ResourceCache[T] {
	c.mu.RLock()
	defer c.mu.RUnlock()

	newCache := NewResourceCache[T]()
	for _, r := range c.resources {
		newCache.Set(r)
	}
	return newCache
}

type DisplayValues struct {
	// The key is the display value shown to the user.
	// The value is the ID of the resource to track back after selection.
	values map[string]string
}

func NewDisplayValues() *DisplayValues {
	return &DisplayValues{
		values: make(map[string]string),
	}
}

func (d *DisplayValues) Set(displayName, resourceID string) {
	d.values[displayName] = resourceID
}

func (d *DisplayValues) Values() []string {
	return slices.Sorted(maps.Keys(d.values))
}
