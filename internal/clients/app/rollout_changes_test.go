package app

import (
	"regexp"
	"sort"
	"testing"

	"k8s.io/utils/ptr"

	"github.com/SAP/crossplane-provider-cloudfoundry/apis/resources/v1alpha1"
)

const rollingTestImage = "nginx:latest"

// rollingSpec returns a rolling spec matching rollingManifest's name and image, changed by mods.
func rollingSpec(mods ...func(*v1alpha1.AppParameters)) v1alpha1.AppParameters {
	spec := v1alpha1.AppParameters{
		Name:      "test-app",
		Lifecycle: "docker",
		Strategy:  ptr.To(DeploymentStrategyRolling),
		Docker:    &v1alpha1.DockerConfiguration{Image: rollingTestImage},
	}
	for _, mod := range mods {
		mod(&spec)
	}
	return spec
}

// rollingManifest returns a CF generated manifest with the given processes block.
func rollingManifest(processes string) string {
	return "applications:\n- name: test-app\n  docker:\n    image: " + rollingTestImage + "\n  processes:\n" + processes
}

// webProcess returns a processes block with one web process carrying the given extra lines.
func webProcess(lines ...string) string {
	s := "  - type: web\n    instances: 2\n    memory: 1024M\n    disk_quota: 1024M\n"
	for _, l := range lines {
		s += "    " + l + "\n"
	}
	return s
}

func withProcesses(p ...v1alpha1.ProcessConfiguration) func(*v1alpha1.AppParameters) {
	return func(s *v1alpha1.AppParameters) { s.Processes = p }
}

func web(mod func(*v1alpha1.ProcessConfiguration)) v1alpha1.ProcessConfiguration {
	p := v1alpha1.ProcessConfiguration{Type: ptr.To("web")}
	mod(&p)
	return p
}

func TestDetectChanges_Rolling(t *testing.T) {
	tests := []struct {
		name       string
		spec       v1alpha1.AppParameters
		manifest   string
		wantFields []string
		wantErr    bool
		check      func(t *testing.T, cd *ChangeDetection)
	}{
		{
			name: "NoneIgnoresProcesses",
			spec: rollingSpec(func(s *v1alpha1.AppParameters) { s.Strategy = nil },
				withProcesses(web(func(p *v1alpha1.ProcessConfiguration) { p.Memory = ptr.To("2G") }))),
			manifest:   rollingManifest(webProcess()),
			wantFields: []string{},
		},
		{
			name:       "MemoryUnits/1G",
			spec:       rollingSpec(withProcesses(web(func(p *v1alpha1.ProcessConfiguration) { p.Memory = ptr.To("1G") }))),
			manifest:   rollingManifest(webProcess()),
			wantFields: []string{},
		},
		{
			name:       "MemoryUnits/1024MB",
			spec:       rollingSpec(withProcesses(web(func(p *v1alpha1.ProcessConfiguration) { p.Memory = ptr.To("1024MB") }))),
			manifest:   rollingManifest(webProcess()),
			wantFields: []string{},
		},
		{
			name:       "MemoryUnits/512mb",
			spec:       rollingSpec(withProcesses(web(func(p *v1alpha1.ProcessConfiguration) { p.Memory = ptr.To("512mb") }))),
			manifest:   rollingManifest("  - type: web\n    memory: 512M\n"),
			wantFields: []string{},
		},
		{
			name:       "MemoryUnits/1.5G",
			spec:       rollingSpec(withProcesses(web(func(p *v1alpha1.ProcessConfiguration) { p.Memory = ptr.To("1.5G") }))),
			manifest:   rollingManifest("  - type: web\n    memory: 1536M\n"),
			wantFields: []string{},
		},
		{
			name:       "MemoryUnits/2G",
			spec:       rollingSpec(withProcesses(web(func(p *v1alpha1.ProcessConfiguration) { p.Memory = ptr.To("2G") }))),
			manifest:   rollingManifest(webProcess()),
			wantFields: []string{"processes"},
		},
		{
			name:       "MemoryUnits/1Gi",
			spec:       rollingSpec(withProcesses(web(func(p *v1alpha1.ProcessConfiguration) { p.Memory = ptr.To("1Gi") }))),
			manifest:   rollingManifest(webProcess()),
			wantFields: []string{},
		},
		{
			name:       "MemoryUnits/spaces",
			spec:       rollingSpec(withProcesses(web(func(p *v1alpha1.ProcessConfiguration) { p.Memory = ptr.To(" 1G ") }))),
			manifest:   rollingManifest(webProcess()),
			wantFields: []string{},
		},
		{
			name:       "DiskUnits",
			spec:       rollingSpec(withProcesses(web(func(p *v1alpha1.ProcessConfiguration) { p.DiskQuota = ptr.To("1G") }))),
			manifest:   rollingManifest(webProcess()),
			wantFields: []string{},
		},
		{
			name:     "InvalidSize",
			spec:     rollingSpec(withProcesses(web(func(p *v1alpha1.ProcessConfiguration) { p.Memory = ptr.To("abc") }))),
			manifest: rollingManifest(webProcess()),
			wantErr:  true,
		},
		{
			name:       "ZeroValuesUnset/memory",
			spec:       rollingSpec(withProcesses(web(func(p *v1alpha1.ProcessConfiguration) { p.Memory = ptr.To("") }))),
			manifest:   rollingManifest(webProcess()),
			wantFields: []string{},
		},
		{
			name:       "Command/differs",
			spec:       rollingSpec(withProcesses(web(func(p *v1alpha1.ProcessConfiguration) { p.Command = ptr.To("./new") }))),
			manifest:   rollingManifest(webProcess("command: ./old")),
			wantFields: []string{"processes"},
		},
		{
			name:       "Command/unsetInSpec",
			spec:       rollingSpec(withProcesses(web(func(p *v1alpha1.ProcessConfiguration) {}))),
			manifest:   rollingManifest(webProcess("command: ./old")),
			wantFields: []string{},
		},
		{
			name:       "ZeroValuesUnset/command",
			spec:       rollingSpec(withProcesses(web(func(p *v1alpha1.ProcessConfiguration) { p.Command = ptr.To("") }))),
			manifest:   rollingManifest(webProcess("command: ./old")),
			wantFields: []string{},
		},
		{
			name:       "ZeroValuesUnset/timeout",
			spec:       rollingSpec(withProcesses(web(func(p *v1alpha1.ProcessConfiguration) { p.Timeout = ptr.To[uint](0) }))),
			manifest:   rollingManifest(webProcess("timeout: 60")),
			wantFields: []string{},
		},
		{
			name: "ZeroValuesUnset/endpoint",
			spec: rollingSpec(withProcesses(web(func(p *v1alpha1.ProcessConfiguration) {
				p.HealthCheckType = ptr.To("http")
				p.HealthCheckHTTPEndpoint = ptr.To("")
			}))),
			manifest:   rollingManifest(webProcess("health-check-type: http", "health-check-http-endpoint: /b")),
			wantFields: []string{},
		},
		{
			name:       "HealthCheck/type",
			spec:       rollingSpec(withProcesses(web(func(p *v1alpha1.ProcessConfiguration) { p.HealthCheckType = ptr.To("process") }))),
			manifest:   rollingManifest(webProcess("health-check-type: port")),
			wantFields: []string{"processes"},
		},
		{
			name:       "HealthCheck/interval",
			spec:       rollingSpec(withProcesses(web(func(p *v1alpha1.ProcessConfiguration) { p.HealthCheckInterval = ptr.To[uint](10) }))),
			manifest:   rollingManifest(webProcess("health-check-interval: 5")),
			wantFields: []string{"processes"},
		},
		{
			name:       "HealthCheck/invocationTimeout",
			spec:       rollingSpec(withProcesses(web(func(p *v1alpha1.ProcessConfiguration) { p.HealthCheckInvocationTimeout = ptr.To[uint](10) }))),
			manifest:   rollingManifest(webProcess("health-check-invocation-timeout: 5")),
			wantFields: []string{"processes"},
		},
		{
			name:       "HealthCheck/timeout",
			spec:       rollingSpec(withProcesses(web(func(p *v1alpha1.ProcessConfiguration) { p.Timeout = ptr.To[uint](120) }))),
			manifest:   rollingManifest(webProcess("timeout: 60")),
			wantFields: []string{"processes"},
		},
		{
			name: "EndpointHTTP/specType",
			spec: rollingSpec(withProcesses(web(func(p *v1alpha1.ProcessConfiguration) {
				p.HealthCheckType = ptr.To("http")
				p.HealthCheckHTTPEndpoint = ptr.To("/a")
			}))),
			manifest:   rollingManifest(webProcess("health-check-type: http", "health-check-http-endpoint: /b")),
			wantFields: []string{"processes"},
		},
		{
			name: "EndpointHTTP/manifestType",
			spec: rollingSpec(withProcesses(web(func(p *v1alpha1.ProcessConfiguration) {
				p.HealthCheckHTTPEndpoint = ptr.To("/a")
			}))),
			manifest:   rollingManifest(webProcess("health-check-type: http", "health-check-http-endpoint: /b")),
			wantFields: []string{"processes"},
		},
		{
			name: "EndpointNonHTTP",
			spec: rollingSpec(withProcesses(web(func(p *v1alpha1.ProcessConfiguration) {
				p.HealthCheckType = ptr.To("port")
				p.HealthCheckHTTPEndpoint = ptr.To("/a")
			}))),
			manifest:   rollingManifest(webProcess("health-check-type: port")),
			wantFields: []string{},
		},
		{
			name:       "TypelessEntry",
			spec:       rollingSpec(withProcesses(v1alpha1.ProcessConfiguration{Memory: ptr.To("2G")})),
			manifest:   rollingManifest(webProcess()),
			wantFields: []string{},
		},
		{
			name: "MissingProcessType",
			spec: rollingSpec(withProcesses(v1alpha1.ProcessConfiguration{
				Type:   ptr.To("worker"),
				Memory: ptr.To("1024M"),
			})),
			manifest:   rollingManifest(webProcess()),
			wantFields: []string{"processes"},
		},
		{
			name:       "Instances",
			spec:       rollingSpec(withProcesses(web(func(p *v1alpha1.ProcessConfiguration) { p.Instances = ptr.To[uint](3) }))),
			manifest:   rollingManifest(webProcess()),
			wantFields: []string{"instances"},
			check: func(t *testing.T, cd *ChangeDetection) {
				if cd.NeedsRollout() {
					t.Errorf("NeedsRollout() = true, want false")
				}
				if !cd.InPlace() {
					t.Errorf("InPlace() = false, want true")
				}
			},
		},
		{
			name: "Readiness/type",
			spec: rollingSpec(func(s *v1alpha1.AppParameters) {
				s.ReadinessHealthCheckType = ptr.To("process")
			}),
			manifest:   rollingManifest(webProcess("readiness-health-check-type: port")),
			wantFields: []string{"readiness"},
		},
		{
			name: "Readiness/interval",
			spec: rollingSpec(func(s *v1alpha1.AppParameters) {
				s.ReadinessHealthCheckInterval = ptr.To[uint](10)
			}),
			manifest:   rollingManifest(webProcess("readiness-health-check-interval: 5")),
			wantFields: []string{"readiness"},
		},
		{
			name: "ZeroValuesUnset/readinessInterval",
			spec: rollingSpec(func(s *v1alpha1.AppParameters) {
				s.ReadinessHealthCheckInterval = ptr.To[uint](0)
			}),
			manifest:   rollingManifest(webProcess("readiness-health-check-interval: 5")),
			wantFields: []string{},
		},
		{
			name: "ReadinessWithWebEntry",
			spec: rollingSpec(func(s *v1alpha1.AppParameters) {
				s.ReadinessHealthCheckType = ptr.To("process")
				s.LogRateLimitPerSecond = ptr.To("2M")
			}, withProcesses(web(func(p *v1alpha1.ProcessConfiguration) {}))),
			manifest:   rollingManifest(webProcess("readiness-health-check-type: port", "log-rate-limit-per-second: 1M")),
			wantFields: []string{},
		},
		{
			name: "ReadinessInvocationTimeout",
			spec: rollingSpec(func(s *v1alpha1.AppParameters) {
				s.ReadinessHealthCheckInvocationTimeout = ptr.To[uint](10)
			}),
			manifest:   rollingManifest(webProcess("readiness-health-invocation-timeout: 5")),
			wantFields: []string{},
		},
		{
			name:       "LogRate/1024K",
			spec:       rollingSpec(func(s *v1alpha1.AppParameters) { s.LogRateLimitPerSecond = ptr.To("1024K") }),
			manifest:   rollingManifest(webProcess("log-rate-limit-per-second: 1M")),
			wantFields: []string{},
		},
		{
			name:       "LogRate/2M",
			spec:       rollingSpec(func(s *v1alpha1.AppParameters) { s.LogRateLimitPerSecond = ptr.To("2M") }),
			manifest:   rollingManifest(webProcess("log-rate-limit-per-second: 1M")),
			wantFields: []string{"log_rate_limit"},
		},
		{
			name:       "LogRate/fractionTruncated",
			spec:       rollingSpec(func(s *v1alpha1.AppParameters) { s.LogRateLimitPerSecond = ptr.To("1.2K") }),
			manifest:   rollingManifest(webProcess("log-rate-limit-per-second: 1228B")),
			wantFields: []string{},
		},
		{
			name:       "LogRate/zero",
			spec:       rollingSpec(func(s *v1alpha1.AppParameters) { s.LogRateLimitPerSecond = ptr.To("0") }),
			manifest:   rollingManifest(webProcess("log-rate-limit-per-second: 0T")),
			wantFields: []string{},
		},
		{
			name:       "LogRate/unlimited",
			spec:       rollingSpec(func(s *v1alpha1.AppParameters) { s.LogRateLimitPerSecond = ptr.To("-1") }),
			manifest:   rollingManifest(webProcess("log-rate-limit-per-second: -1")),
			wantFields: []string{},
		},
		{
			name:       "ImageAndEnv",
			spec:       rollingSpec(func(s *v1alpha1.AppParameters) { s.Docker.Image = "nginx:1.21" }),
			manifest:   rollingManifest(webProcess()),
			wantFields: []string{"docker_image"},
			check: func(t *testing.T, cd *ChangeDetection) {
				if !cd.NeedsRollout() {
					t.Errorf("NeedsRollout() = false, want true")
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status := v1alpha1.AppObservation{Name: "test-app", AppManifest: tt.manifest}
			cd, err := DetectChanges(nil, tt.spec, status)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("DetectChanges() error = nil, want error")
				}
				return
			}
			if err != nil {
				t.Fatalf("DetectChanges() error = %v", err)
			}
			got := make([]string, 0, len(cd.ChangedFields))
			for f := range cd.ChangedFields {
				got = append(got, f)
			}
			sort.Strings(got)
			want := append([]string{}, tt.wantFields...)
			sort.Strings(want)
			if len(got) != len(want) {
				t.Fatalf("ChangedFields = %v, want %v", got, want)
			}
			for i := range got {
				if got[i] != want[i] {
					t.Fatalf("ChangedFields = %v, want %v", got, want)
				}
			}
			if tt.check != nil {
				tt.check(t, cd)
			}
		})
	}
}

func TestSpecFingerprint(t *testing.T) {
	worker := v1alpha1.ProcessConfiguration{Type: ptr.To("worker"), Memory: ptr.To("256M")}
	webMem := func(m string) v1alpha1.ProcessConfiguration {
		return web(func(p *v1alpha1.ProcessConfiguration) { p.Memory = ptr.To(m) })
	}
	base := func(mods ...func(*v1alpha1.AppParameters)) v1alpha1.AppParameters {
		all := append([]func(*v1alpha1.AppParameters){func(s *v1alpha1.AppParameters) {
			s.Environment = map[string]string{"A": "1", "B": "2"}
		}, withProcesses(webMem("1G"), worker)}, mods...)
		return rollingSpec(all...)
	}

	fp := func(t *testing.T, spec v1alpha1.AppParameters) string {
		t.Helper()
		got, err := SpecFingerprint("uid", spec)
		if err != nil {
			t.Fatalf("SpecFingerprint() error = %v", err)
		}
		return got
	}

	t.Run("Format", func(t *testing.T) {
		if got := fp(t, base()); !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(got) {
			t.Errorf("SpecFingerprint() = %q, want 64 lowercase hex chars", got)
		}
	})

	t.Run("InvalidSize", func(t *testing.T) {
		if _, err := SpecFingerprint("uid", base(withProcesses(webMem("abc")))); err == nil {
			t.Errorf("SpecFingerprint() error = nil, want error")
		}
	})

	t.Run("DependsOnUID", func(t *testing.T) {
		a, err := SpecFingerprint("uid-a", base())
		if err != nil {
			t.Fatalf("SpecFingerprint() error = %v", err)
		}
		if a == fp(t, base()) {
			t.Errorf("SpecFingerprint() equal for different UIDs: %s", a)
		}
	})

	equal := map[string]v1alpha1.AppParameters{
		"ProcessOrder": base(withProcesses(worker, webMem("1G"))),
		"MemoryUnits":  base(withProcesses(webMem("1024M"), worker)),
		"Instances": base(withProcesses(web(func(p *v1alpha1.ProcessConfiguration) {
			p.Memory = ptr.To("1G")
			p.Instances = ptr.To[uint](5)
		}), worker)),
		"ReadinessInvocationTimeout": base(func(s *v1alpha1.AppParameters) {
			s.ReadinessHealthCheckInvocationTimeout = ptr.To[uint](10)
		}),
		"TypelessEntry": base(withProcesses(webMem("1G"), worker, v1alpha1.ProcessConfiguration{Memory: ptr.To("2G")})),
	}
	for name, spec := range equal {
		t.Run("Equal/"+name, func(t *testing.T) {
			if a, b := fp(t, base()), fp(t, spec); a != b {
				t.Errorf("SpecFingerprint() differs: %s vs %s", a, b)
			}
		})
	}

	different := map[string]v1alpha1.AppParameters{
		"Image":     base(func(s *v1alpha1.AppParameters) { s.Docker.Image = "nginx:1.21" }),
		"EnvValue":  base(func(s *v1alpha1.AppParameters) { s.Environment = map[string]string{"A": "1", "B": "3"} }),
		"WebMemory": base(withProcesses(webMem("2G"), worker)),
	}
	for name, spec := range different {
		t.Run("Different/"+name, func(t *testing.T) {
			if a, b := fp(t, base()), fp(t, spec); a == b {
				t.Errorf("SpecFingerprint() equal for different specs: %s", a)
			}
		})
	}
}
