package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/cloudfoundry/go-cfclient/v3/operation"
	"github.com/cloudfoundry/go-cfclient/v3/resource"
	"github.com/google/go-cmp/cmp"
	"github.com/stretchr/testify/mock"
	"gopkg.in/yaml.v3"

	"github.com/SAP/crossplane-provider-cloudfoundry/internal/clients/fake"
)

// rolloutCF is a minimal CF API serving the requests of the rollout client.
// It records the request bodies and answers jobs and builds with the configured state.
type rolloutCF struct {
	mu         sync.Mutex
	jobState   string
	jobErrors  string
	buildState string
	buildError string

	manifest        string
	newestPackage   string // image of the app's newest docker package; empty for none
	packageStaged   bool   // the newest package has a staged droplet before any build
	packageOrder    string
	packages        []resource.PackageCreate
	builds          []resource.BuildCreate
	dropletStates   string
	currentDroplets []resource.ToOneRelationship
}

func (f *rolloutCF) handler(t *testing.T, serverURL *string) http.Handler {
	mux := http.NewServeMux()
	write := func(w http.ResponseWriter, status int, body string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
	decode := func(r *http.Request, v any) {
		if err := json.NewDecoder(r.Body).Decode(v); err != nil {
			t.Errorf("cannot decode %s %s: %v", r.Method, r.URL.Path, err)
		}
	}
	mux.HandleFunc("POST /oauth/token", func(w http.ResponseWriter, r *http.Request) {
		write(w, http.StatusOK, `{"token_type":"bearer","access_token":"token","refresh_token":"refresh","expires_in":3600}`)
	})
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		write(w, http.StatusOK, fmt.Sprintf(`{"links":{"login":{"href":%q},"uaa":{"href":%q}}}`, *serverURL, *serverURL))
	})
	mux.HandleFunc("GET /v3/apps/"+testAppGUID, func(w http.ResponseWriter, r *http.Request) {
		write(w, http.StatusOK, fmt.Sprintf(`{"guid":%q,"name":"test-app","relationships":{"space":{"data":{"guid":%q}}}}`, testAppGUID, testSpaceGUID))
	})
	mux.HandleFunc("POST /v3/spaces/"+testSpaceGUID+"/actions/apply_manifest", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("cannot read manifest: %v", err)
		}
		f.mu.Lock()
		f.manifest = string(body)
		f.mu.Unlock()
		w.Header().Set("Location", *serverURL+"/v3/jobs/"+testJobGUID)
		write(w, http.StatusAccepted, "")
	})
	mux.HandleFunc("GET /v3/jobs/"+testJobGUID, func(w http.ResponseWriter, r *http.Request) {
		write(w, http.StatusOK, fmt.Sprintf(`{"guid":%q,"state":%q,"errors":[%s]}`, testJobGUID, f.jobState, f.jobErrors))
	})
	mux.HandleFunc("POST /v3/packages", func(w http.ResponseWriter, r *http.Request) {
		var pkg resource.PackageCreate
		decode(r, &pkg)
		f.mu.Lock()
		f.packages = append(f.packages, pkg)
		f.mu.Unlock()
		write(w, http.StatusCreated, fmt.Sprintf(`{"guid":%q,"type":"docker","state":"READY","data":{}}`, testPkgGUID))
	})
	mux.HandleFunc("POST /v3/builds", func(w http.ResponseWriter, r *http.Request) {
		var build resource.BuildCreate
		decode(r, &build)
		f.mu.Lock()
		f.builds = append(f.builds, build)
		f.mu.Unlock()
		write(w, http.StatusCreated, fmt.Sprintf(`{"guid":%q,"state":"STAGING"}`, testBuildGUID))
	})
	mux.HandleFunc("GET /v3/builds/"+testBuildGUID, func(w http.ResponseWriter, r *http.Request) {
		write(w, http.StatusOK, fmt.Sprintf(`{"guid":%q,"state":%q,"error":%q}`, testBuildGUID, f.buildState, f.buildError))
	})
	mux.HandleFunc("GET /v3/apps/"+testAppGUID+"/packages", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.packageOrder = r.URL.Query().Get("order_by")
		f.mu.Unlock()
		if f.newestPackage == "" {
			write(w, http.StatusOK, `{"pagination":{"total_results":0,"total_pages":1},"resources":[]}`)
			return
		}
		write(w, http.StatusOK, fmt.Sprintf(`{"pagination":{"total_results":1,"total_pages":1},"resources":[{"guid":%q,"type":"docker","state":"READY","data":{"image":%q}}]}`, testPkgGUID, f.newestPackage))
	})
	mux.HandleFunc("GET /v3/packages/"+testPkgGUID+"/droplets", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.dropletStates = r.URL.Query().Get("states")
		staged := f.packageStaged || len(f.builds) > 0
		f.mu.Unlock()
		if !staged {
			write(w, http.StatusOK, `{"pagination":{"total_results":0,"total_pages":1},"resources":[]}`)
			return
		}
		write(w, http.StatusOK, fmt.Sprintf(`{"pagination":{"total_results":1,"total_pages":1},"resources":[{"guid":%q,"state":"STAGED"}]}`, testDropletGUID))
	})
	mux.HandleFunc("PATCH /v3/apps/"+testAppGUID+"/relationships/current_droplet", func(w http.ResponseWriter, r *http.Request) {
		var rel resource.ToOneRelationship
		decode(r, &rel)
		f.mu.Lock()
		f.currentDroplets = append(f.currentDroplets, rel)
		f.mu.Unlock()
		write(w, http.StatusOK, fmt.Sprintf(`{"data":{"guid":%q}}`, testDropletGUID))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		write(w, http.StatusNotFound, "")
	})
	return mux
}

func newFakeCFRolloutClient(t *testing.T, f *rolloutCF) RolloutClient {
	t.Helper()
	return NewRolloutClient(newTestCFClient(t, func(serverURL *string) http.Handler {
		return f.handler(t, serverURL)
	}))
}

func TestApplyManifest(t *testing.T) {
	tests := map[string]struct {
		jobState  string
		jobErrors string
		wantErr   string
	}{
		"JobComplete": {
			jobState: "COMPLETE",
		},
		"JobFailed": {
			jobState:  "FAILED",
			jobErrors: `{"code":10008,"title":"CF-UnprocessableEntity","detail":"manifest is invalid"}`,
			wantErr:   "manifest is invalid",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			f := &rolloutCF{jobState: tc.jobState, jobErrors: tc.jobErrors}
			manifest := &operation.AppManifest{
				Name:   "test-app",
				Docker: &operation.AppManifestDocker{Image: "registry.example.com/team/app:2.0"},
				Env:    map[string]string{"KEY": "value"},
			}

			err := newFakeCFRolloutClient(t, f).ApplyManifest(context.Background(), testAppGUID, manifest)

			if tc.wantErr == "" && err != nil {
				t.Fatalf("ApplyManifest() error = %v", err)
			}
			if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("ApplyManifest() error = %v, want error containing %q", err, tc.wantErr)
			}
			var got struct {
				Applications []struct {
					Name   string            `yaml:"name"`
					Docker map[string]string `yaml:"docker"`
					Env    map[string]string `yaml:"env"`
				} `yaml:"applications"`
			}
			if err := yaml.Unmarshal([]byte(f.manifest), &got); err != nil {
				t.Fatalf("cannot parse applied manifest %q: %v", f.manifest, err)
			}
			if len(got.Applications) != 1 {
				t.Fatalf("applied manifest has %d applications, want 1:\n%s", len(got.Applications), f.manifest)
			}
			app := got.Applications[0]
			if app.Name != "test-app" {
				t.Errorf("applications[0].name = %q, want %q", app.Name, "test-app")
			}
			if app.Docker["image"] != "registry.example.com/team/app:2.0" {
				t.Errorf("applications[0].docker.image = %q, want %q", app.Docker["image"], "registry.example.com/team/app:2.0")
			}
			if diff := cmp.Diff(map[string]string{"KEY": "value"}, app.Env); diff != "" {
				t.Errorf("applications[0].env -want +got:\n%s", diff)
			}
		})
	}
}

func TestStageDockerImage(t *testing.T) {
	const image = "registry.example.com/team/app:2.0"
	tests := map[string]struct {
		creds         *DockerCredentials
		newestPackage string
		packageStaged bool
		buildState    string
		buildError    string
		wantUsername  string
		wantPassword  string
		wantDroplet   string
		wantReuse     bool
		wantErr       string
	}{
		"StagedWithCredentials": {
			creds:        &DockerCredentials{Username: "user", Password: "secret"},
			buildState:   "STAGED",
			wantUsername: "user",
			wantPassword: "secret",
			wantDroplet:  testDropletGUID,
		},
		"StagedWithoutCredentialsIgnoresEnv": {
			buildState:  "STAGED",
			wantDroplet: testDropletGUID,
		},
		"BuildFailed": {
			creds:        &DockerCredentials{Username: "user", Password: "secret"},
			buildState:   "FAILED",
			buildError:   "StagingError - image not found",
			wantUsername: "user",
			wantPassword: "secret",
			wantErr:      "StagingError - image not found",
		},
		"ReusesStagedDropletOfImage": {
			creds:         &DockerCredentials{Username: "user", Password: "secret"},
			newestPackage: image,
			packageStaged: true,
			wantDroplet:   testDropletGUID,
			wantReuse:     true,
		},
		"StagesWhenNewestPackageHasOtherImage": {
			newestPackage: "registry.example.com/team/app:1.0",
			packageStaged: true,
			buildState:    "STAGED",
			wantDroplet:   testDropletGUID,
		},
		"StagesWhenNewestPackageIsNotStaged": {
			newestPackage: image,
			buildState:    "STAGED",
			wantDroplet:   testDropletGUID,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Setenv("CF_DOCKER_PASSWORD", "leak")
			f := &rolloutCF{newestPackage: tc.newestPackage, packageStaged: tc.packageStaged, buildState: tc.buildState, buildError: tc.buildError}

			got, err := newFakeCFRolloutClient(t, f).StageDockerImage(context.Background(), testAppGUID, image, tc.creds)

			if tc.wantErr == "" && err != nil {
				t.Fatalf("StageDockerImage() error = %v", err)
			}
			if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("StageDockerImage() error = %v, want error containing %q", err, tc.wantErr)
			}
			if got != tc.wantDroplet {
				t.Errorf("StageDockerImage() = %q, want %q", got, tc.wantDroplet)
			}
			if f.packageOrder != "-created_at" {
				t.Errorf("package list order_by = %q, want -created_at", f.packageOrder)
			}
			if tc.wantErr == "" && f.dropletStates != "STAGED" {
				t.Errorf("droplet list states filter = %q, want STAGED", f.dropletStates)
			}
			if tc.wantReuse {
				if len(f.packages) != 0 || len(f.builds) != 0 {
					t.Errorf("got %d package and %d build requests, want none", len(f.packages), len(f.builds))
				}
				return
			}
			if len(f.packages) != 1 {
				t.Fatalf("got %d package requests, want 1", len(f.packages))
			}
			pkg := f.packages[0]
			if pkg.Type != "docker" {
				t.Errorf("package type = %q, want docker", pkg.Type)
			}
			if pkg.Relationships.App.Data == nil || pkg.Relationships.App.Data.GUID != testAppGUID {
				t.Errorf("package app relationship = %+v, want %q", pkg.Relationships.App.Data, testAppGUID)
			}
			if pkg.Data == nil {
				t.Fatal("package request has no data")
			}
			if pkg.Data.Image != image {
				t.Errorf("package data.image = %q, want %q", pkg.Data.Image, image)
			}
			// Empty credentials are omitted from the request.
			var gotCreds DockerCredentials
			if pkg.Data.DockerCredentials != nil {
				gotCreds = *pkg.Data.DockerCredentials
			}
			if gotCreds.Username != tc.wantUsername {
				t.Errorf("package data.username = %q, want %q", gotCreds.Username, tc.wantUsername)
			}
			if gotCreds.Password != tc.wantPassword {
				t.Errorf("package data.password = %q, want %q", gotCreds.Password, tc.wantPassword)
			}
			if len(f.builds) != 1 || f.builds[0].Package.GUID != testPkgGUID {
				t.Fatalf("build requests = %+v, want one for package %q", f.builds, testPkgGUID)
			}
			if lc := f.builds[0].Lifecycle; lc == nil || lc.Type != "docker" {
				t.Errorf("build lifecycle = %+v, want docker", lc)
			}
		})
	}
}

func TestAssignDroplet(t *testing.T) {
	f := &rolloutCF{}

	if err := newFakeCFRolloutClient(t, f).AssignDroplet(context.Background(), testAppGUID, testDropletGUID); err != nil {
		t.Fatalf("AssignDroplet() error = %v", err)
	}

	if len(f.currentDroplets) != 1 || f.currentDroplets[0].Data == nil || f.currentDroplets[0].Data.GUID != testDropletGUID {
		t.Errorf("current droplet requests = %+v, want one with data.guid %q", f.currentDroplets, testDropletGUID)
	}
}

func TestApplySpec(t *testing.T) {
	spec := testDockerSpec()
	spec.Environment = map[string]string{"KEY": "value"}
	creds := &DockerCredentials{Username: "user", Password: "secret"}
	want, err := newManifestFromSpec(spec, creds)
	if err != nil {
		t.Fatalf("newManifestFromSpec() error = %v", err)
	}
	m := &fake.MockRollout{}
	m.On("ApplyManifest", testAppGUID, mock.Anything).Return(nil)
	c := &Client{Rollouts: m}

	if err := c.ApplySpec(context.Background(), testAppGUID, spec, creds); err != nil {
		t.Fatalf("ApplySpec() error = %v", err)
	}

	m.AssertNumberOfCalls(t, "ApplyManifest", 1)
	got := m.Calls[0].Arguments.Get(1).(*operation.AppManifest)
	if !cmp.Equal(want, got) {
		t.Errorf("ApplySpec() manifest -want +got:\n%s", cmp.Diff(want, got))
	}
}
