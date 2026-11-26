package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/cloudfoundry/go-cfclient/v3/operation"
	"github.com/pkg/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"

	"github.com/SAP/crossplane-provider-cloudfoundry/apis/resources/v1alpha1"
)

const (
	webProcessType    = "web"
	healthCheckHTTP   = "http"
	bytesPerMegabyte  = 1 << 20
	unlimitedByteSize = -1
)

// NeedsRollout reports whether a changed field needs new instances.
func (cd *ChangeDetection) NeedsRollout() bool {
	return cd.hasAny("docker_image", "environment", "processes", "readiness", "log_rate_limit")
}

// InPlace reports whether a changed field applies without new instances.
func (cd *ChangeDetection) InPlace() bool {
	return cd.hasAny("name", "metadata", "instances")
}

func (cd *ChangeDetection) hasAny(fields ...string) bool {
	for _, f := range fields {
		if cd.HasField(f) {
			return true
		}
	}
	return false
}

// rolloutSpec holds exactly the spec values whose change needs a rollout.
// It backs both SpecFingerprint and the rolling change detection.
type rolloutSpec struct {
	Image     string            `json:"image,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	Processes []rolloutProcess  `json:"processes,omitempty"`
	Readiness *rolloutReadiness `json:"readiness,omitempty"`
	LogRate   *int64            `json:"logRate,omitempty"`
}

// rolloutProcess holds the rollout values of one typed processes[] entry; sizes in bytes.
// Empty strings and zeros are unset: the manifest omits them, so CF keeps its value.
type rolloutProcess struct {
	Type                         string  `json:"type"`
	Command                      *string `json:"command,omitempty"`
	Memory                       *int64  `json:"memory,omitempty"`
	DiskQuota                    *int64  `json:"diskQuota,omitempty"`
	HealthCheckType              *string `json:"healthCheckType,omitempty"`
	HealthCheckHTTPEndpoint      *string `json:"healthCheckHTTPEndpoint,omitempty"`
	HealthCheckInterval          *uint   `json:"healthCheckInterval,omitempty"`
	HealthCheckInvocationTimeout *uint   `json:"healthCheckInvocationTimeout,omitempty"`
	Timeout                      *uint   `json:"timeout,omitempty"`
}

// rolloutReadiness holds the top-level readiness values; the invocation timeout is not detected.
type rolloutReadiness struct {
	Type     *string `json:"type,omitempty"`
	Endpoint *string `json:"endpoint,omitempty"`
	Interval *uint   `json:"interval,omitempty"`
}

// newRolloutSpec builds the rollout values of spec. Type-less processes[] entries
// are skipped; readiness and log rate count only without a web entry.
func newRolloutSpec(spec v1alpha1.AppParameters) (*rolloutSpec, error) {
	r := &rolloutSpec{Env: spec.Environment}
	if spec.Docker != nil {
		r.Image = spec.Docker.Image
	}

	hasWeb := false
	for _, p := range spec.Processes {
		t := ptr.Deref(p.Type, "")
		if t == "" {
			continue
		}
		hasWeb = hasWeb || t == webProcessType
		rp, err := newRolloutProcess(t, p)
		if err != nil {
			return nil, err
		}
		r.Processes = append(r.Processes, rp)
	}
	sort.SliceStable(r.Processes, func(i, j int) bool { return r.Processes[i].Type < r.Processes[j].Type })

	if hasWeb {
		return r, nil
	}
	r.Readiness = newRolloutReadiness(spec.ReadinessHealthCheckConfiguration)
	logRate, err := parseOptionalByteSize(spec.LogRateLimitPerSecond)
	if err != nil {
		return nil, err
	}
	r.LogRate = logRate
	return r, nil
}

// newRolloutProcess builds the rollout values of a processes[] entry of type t.
func newRolloutProcess(t string, p v1alpha1.ProcessConfiguration) (rolloutProcess, error) {
	memory, err := parseOptionalByteSize(p.Memory)
	if err != nil {
		return rolloutProcess{}, err
	}
	disk, err := parseOptionalByteSize(p.DiskQuota)
	if err != nil {
		return rolloutProcess{}, err
	}
	return rolloutProcess{
		Type:                         t,
		Command:                      nonZero(p.Command),
		Memory:                       memory,
		DiskQuota:                    disk,
		HealthCheckType:              nonZero(p.HealthCheckType),
		HealthCheckHTTPEndpoint:      nonZero(p.HealthCheckHTTPEndpoint),
		HealthCheckInterval:          nonZero(p.HealthCheckInterval),
		HealthCheckInvocationTimeout: nonZero(p.HealthCheckInvocationTimeout),
		Timeout:                      nonZero(p.Timeout),
	}, nil
}

// newRolloutReadiness returns the readiness rollout values, or nil if none is set.
func newRolloutReadiness(c v1alpha1.ReadinessHealthCheckConfiguration) *rolloutReadiness {
	r := rolloutReadiness{
		Type:     nonZero(c.ReadinessHealthCheckType),
		Endpoint: nonZero(c.ReadinessHealthCheckHTTPEndpoint),
		Interval: nonZero(c.ReadinessHealthCheckInterval),
	}
	if r == (rolloutReadiness{}) {
		return nil
	}
	return &r
}

// nonZero returns p, or nil if p points to the zero value.
func nonZero[T comparable](p *T) *T {
	var zero T
	if p == nil || *p == zero {
		return nil
	}
	return p
}

// SpecFingerprint returns the hex SHA-256 of the App's UID and the spec values
// whose change needs a rollout. The UID, unknown to CF users who see the
// stamped deployment, keeps them from testing guesses of environment values.
func SpecFingerprint(uid types.UID, spec v1alpha1.AppParameters) (string, error) {
	r, err := newRolloutSpec(spec)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(struct {
		UID  types.UID    `json:"uid"`
		Spec *rolloutSpec `json:"spec"`
	}{uid, r})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// detectRollingChanges adds the processes, readiness, log_rate_limit and instances
// changes of spec against the observed manifest, only for fields the spec sets.
// It adds nothing unless spec uses strategy rolling.
func detectRollingChanges(spec v1alpha1.AppParameters, m *operation.AppManifest, changes *ChangeDetection) error {
	if !IsRolling(spec) {
		return nil
	}
	r, err := newRolloutSpec(spec)
	if err != nil {
		return err
	}
	manifestProcesses := processesByType(m)

	changed, err := processesChanged(r.Processes, manifestProcesses)
	if err != nil {
		return err
	}
	if changed {
		changes.ChangedFields["processes"] = struct{}{}
	}
	if instancesChanged(spec.Processes, manifestProcesses) {
		changes.ChangedFields["instances"] = struct{}{}
	}
	return detectWebChanges(r, manifestProcesses[webProcessType], changes)
}

// processesByType indexes the manifest processes by type.
func processesByType(m *operation.AppManifest) map[string]operation.AppManifestProcess {
	byType := map[string]operation.AppManifestProcess{}
	if m.Processes != nil {
		for _, p := range *m.Processes {
			byType[string(p.Type)] = p
		}
	}
	return byType
}

// detectWebChanges adds the readiness and log_rate_limit changes against the manifest web process.
func detectWebChanges(r *rolloutSpec, web operation.AppManifestProcess, changes *ChangeDetection) error {
	if r.Readiness != nil && readinessChanged(*r.Readiness, web) {
		changes.ChangedFields["readiness"] = struct{}{}
	}
	changed, err := logRateChanged(r.LogRate, web)
	if err != nil {
		return err
	}
	if changed {
		changes.ChangedFields["log_rate_limit"] = struct{}{}
	}
	return nil
}

// processesChanged reports whether a typed spec process is missing from or differs from the manifest.
func processesChanged(processes []rolloutProcess, manifest map[string]operation.AppManifestProcess) (bool, error) {
	for _, p := range processes {
		mp, ok := manifest[p.Type]
		if !ok {
			return true, nil
		}
		changed, err := processChanged(p, mp)
		if err != nil || changed {
			return changed, err
		}
	}
	return false, nil
}

// instancesChanged reports whether a typed spec process sets instances that differ from its
// manifest process. A missing manifest process is reported by processesChanged.
func instancesChanged(processes []v1alpha1.ProcessConfiguration, manifest map[string]operation.AppManifestProcess) bool {
	for _, p := range processes {
		t := ptr.Deref(p.Type, "")
		if t == "" || p.Instances == nil {
			continue
		}
		mp, ok := manifest[t]
		if ok && (mp.Instances == nil || *mp.Instances != *p.Instances) {
			return true
		}
	}
	return false
}

// logRateChanged compares the spec log rate in bytes, if set, with the manifest web process.
func logRateChanged(logRate *int64, web operation.AppManifestProcess) (bool, error) {
	if logRate == nil {
		return false, nil
	}
	return byteSizeChanged(*logRate, web.LogRateLimitPerSecond, 1)
}

// processChanged compares the rollout values of a typed spec process with its manifest process.
func processChanged(p rolloutProcess, mp operation.AppManifestProcess) (bool, error) {
	changed, err := processSizesChanged(p, mp)
	if err != nil || changed {
		return changed, err
	}
	effectiveType := ptr.Deref(p.HealthCheckType, string(mp.HealthCheckType))
	return stringChanged(p.Command, mp.Command) ||
		stringChanged(p.HealthCheckType, string(mp.HealthCheckType)) ||
		(effectiveType == healthCheckHTTP && stringChanged(p.HealthCheckHTTPEndpoint, mp.HealthCheckHTTPEndpoint)) ||
		uintChanged(p.HealthCheckInterval, mp.HealthCheckInterval) ||
		uintChanged(p.HealthCheckInvocationTimeout, mp.HealthCheckInvocationTimeout) ||
		uintChanged(p.Timeout, mp.Timeout), nil
}

// processSizesChanged compares the spec memory and disk quota, where set, in whole MB.
func processSizesChanged(p rolloutProcess, mp operation.AppManifestProcess) (bool, error) {
	if p.Memory != nil {
		changed, err := byteSizeChanged(*p.Memory, mp.Memory, bytesPerMegabyte)
		if err != nil || changed {
			return changed, err
		}
	}
	if p.DiskQuota == nil {
		return false, nil
	}
	return byteSizeChanged(*p.DiskQuota, mp.DiskQuota, bytesPerMegabyte)
}

// readinessChanged compares the spec readiness with the manifest web process.
func readinessChanged(r rolloutReadiness, web operation.AppManifestProcess) bool {
	effectiveType := ptr.Deref(r.Type, web.ReadinessHealthCheckType)
	return stringChanged(r.Type, web.ReadinessHealthCheckType) ||
		(effectiveType == healthCheckHTTP && stringChanged(r.Endpoint, web.ReadinessHealthCheckHttpEndpoint)) ||
		uintChanged(r.Interval, web.ReadinessHealthCheckInterval)
}

func stringChanged(spec *string, manifest string) bool {
	return spec != nil && *spec != manifest
}

func uintChanged(spec *uint, manifest uint) bool {
	return spec != nil && *spec != manifest
}

// byteSizeChanged compares spec bytes with a manifest size in whole units of unit bytes.
// A missing manifest value counts as changed.
func byteSizeChanged(spec int64, manifest string, unit int64) (bool, error) {
	if manifest == "" {
		return true, nil
	}
	current, err := parseByteSize(manifest)
	if err != nil {
		return false, err
	}
	if spec == unlimitedByteSize || current == unlimitedByteSize {
		return spec != current, nil
	}
	return spec/unit != current/unit, nil
}

// parseOptionalByteSize parses s, or returns nil if s is unset or empty: the manifest omits an empty size.
func parseOptionalByteSize(s *string) (*int64, error) {
	if ptr.Deref(s, "") == "" {
		return nil, nil
	}
	n, err := parseByteSize(*s)
	if err != nil {
		return nil, err
	}
	return &n, nil
}

// byteSizePattern is CF's size grammar; binary "i" suffixes are the same 1024-based units.
var byteSizePattern = regexp.MustCompile(`(?i)^(\d+(?:\.\d+)?)([KMGT]i?B?|B)$`)

var byteSizeUnits = map[byte]int64{
	'B': 1,
	'K': 1 << 10,
	'M': 1 << 20,
	'G': 1 << 30,
	'T': 1 << 40,
}

// parseByteSize parses a CF size such as 512M, 1.5G, 1Gi or 1024kb into bytes like CF
// does, truncating fractional bytes; -1 means unlimited and a unit-less 0 is 0.
func parseByteSize(s string) (int64, error) {
	s = strings.TrimSpace(s)
	switch s {
	case "-1":
		return unlimitedByteSize, nil
	case "0":
		return 0, nil
	}
	match := byteSizePattern.FindStringSubmatch(s)
	if match == nil {
		return 0, errors.Errorf("invalid size %q: want a number with unit B, K, M, G or T (optionally followed by i and/or B), -1 or 0", s)
	}
	value, err := strconv.ParseFloat(match[1], 64)
	if err != nil {
		return 0, errors.Wrapf(err, "invalid size %q", s)
	}
	return int64(value * float64(byteSizeUnits[strings.ToUpper(match[2])[0]])), nil
}
