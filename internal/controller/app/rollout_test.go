package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	cfresource "github.com/cloudfoundry/go-cfclient/v3/resource"
	"github.com/crossplane/crossplane-runtime/v2/pkg/test"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/stretchr/testify/mock"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	k8s "sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/SAP/crossplane-provider-cloudfoundry/apis/resources/v1alpha1"
	"github.com/SAP/crossplane-provider-cloudfoundry/internal/clients/app"
	"github.com/SAP/crossplane-provider-cloudfoundry/internal/clients/fake"
)

var rolloutNow = time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)

// rollingApp is an App with strategy rolling, image img:1 and env {A: "1"}.
func rollingApp(m ...modifier) *v1alpha1.App {
	return restartApp(append([]modifier{
		withImage("img:1"),
		withEnvironment(map[string]string{"A": "1"}),
		func(r *v1alpha1.App) { r.Spec.ForProvider.Strategy = ptr.To("rolling") },
	}, m...)...)
}

// rollingCFManifest is the CF manifest of my-app running image with env {A: "1"} and the given processes block.
func rollingCFManifest(image, processes string) string {
	return "applications:\n- name: " + name + "\n  docker:\n    image: " + image + "\n  env:\n    A: \"1\"\n" + processes
}

// activeRollout is deploymentGUID as returned by CF while it rolls out.
func activeRollout(createdAt time.Time, healthcheck *time.Time, errMsg string) *cfresource.Deployment {
	d := cfDeployment("ACTIVE", "DEPLOYING", nil)
	d.CreatedAt = createdAt
	d.Status.Details = &cfresource.DeploymentStatusDetails{LastSuccessfulHealthcheck: healthcheck, Error: errMsg}
	return d
}

// specRollout is the status record of deploymentGUID rolling out spec h.
func specRollout(state, reason, h string) *v1alpha1.AppDeploymentObservation {
	d := trackedDeployment(state, reason, "")
	d.Spec = h
	return d
}

func TestObserveRollout(t *testing.T) {
	matching := rollingCFManifest("img:1", "")
	const h0, d0 = "0ld5pec", "d0"
	// The stall message of a deployment created at now-11m that never passed a healthcheck.
	const stalledNoProgressMsg = "rolling deployment " + deploymentGUID + " is stalled: no progress since 2026-11-26T11:49:00Z"
	stalledNoProgressCond := xpv2.Condition{
		Type: xpv2.TypeReady, Status: corev1.ConditionFalse, Reason: "DeploymentStalled",
		Message: stalledNoProgressMsg, LastTransitionTime: metav1.NewTime(rolloutNow.Add(-time.Hour)),
	}
	// Ready conditions stored by an earlier Observe, an hour ago.
	old := metav1.NewTime(rolloutNow.Add(-time.Hour))
	deployingCond := xpv2.Condition{
		Type: xpv2.TypeReady, Status: corev1.ConditionFalse, Reason: "Deploying",
		Message: "rolling deployment " + deploymentGUID + " is rolling out the spec", LastTransitionTime: old,
	}
	failedCond := xpv2.Condition{
		Type: xpv2.TypeReady, Status: corev1.ConditionFalse, Reason: "DeploymentFailed",
		Message: "rolling deployment d0 of the spec failed; change the spec or set the restart annotation to retry", LastTransitionTime: old,
	}
	none := func(r *v1alpha1.App) { r.Spec.ForProvider.Strategy = nil }

	type rec = func(h string) *v1alpha1.AppRolloutObservation
	record := func(spec, deployment, outcome string) rec {
		return func(h string) *v1alpha1.AppRolloutObservation {
			if spec == "H" {
				spec = h
			}
			return &v1alpha1.AppRolloutObservation{Spec: spec, Deployment: deployment, Outcome: outcome}
		}
	}

	cases := map[string]struct {
		mods        []modifier
		manifest    string
		manifestErr error
		lastRollout rec
		deployment  func(h string) *v1alpha1.AppDeploymentObservation
		deployments func(m *fake.MockDeployment)
		statusErr   error
		now         time.Time

		wantUpToDate    bool
		wantErr         string
		wantLastRollout rec
		wantReady       string
		wantWrites      int
		wantEvents      []string
		wantMessage     string
		wantCondition   *xpv2.Condition
		// The Ready condition must have a transition time other than old.
		wantNewTime bool
	}{
		"SwitchRecordsBaseline": {
			manifest:        matching,
			wantUpToDate:    true,
			wantLastRollout: record("H", "", app.OutcomeBaseline),
			wantReady:       "Available",
		},
		"BaselineAfterOlderSuccess": {
			manifest:        matching,
			lastRollout:     record(h0, d0, app.OutcomeSucceeded),
			wantUpToDate:    true,
			wantLastRollout: record("H", "", app.OutcomeBaseline),
			wantReady:       "Available",
		},
		"NoBaselineAfterUnsettled/Pending": {
			manifest:        matching,
			lastRollout:     record(h0, "", app.OutcomePending),
			wantLastRollout: record(h0, "", app.OutcomePending),
			wantReady:       "Available",
		},
		"NoBaselineAfterUnsettled/Deploying": {
			manifest:        matching,
			lastRollout:     record(h0, d0, app.OutcomeDeploying),
			wantLastRollout: record(h0, d0, app.OutcomeDeploying),
			wantReady:       "Available",
		},
		"NoBaselineAfterUnsettled/Failed": {
			manifest:        matching,
			lastRollout:     record(h0, d0, app.OutcomeFailed),
			wantLastRollout: record(h0, d0, app.OutcomeFailed),
			wantReady:       "Available",
		},
		"NoBaselineAfterUnsettled/Interrupted": {
			manifest:        matching,
			lastRollout:     record(h0, d0, app.OutcomeInterrupted),
			wantLastRollout: record(h0, d0, app.OutcomeInterrupted),
			wantReady:       "Available",
		},
		"DriftAfterSuccess": {
			manifest:        rollingCFManifest("img:0", ""),
			lastRollout:     record("H", d0, app.OutcomeSucceeded),
			wantLastRollout: record("H", d0, app.OutcomeSucceeded),
			wantReady:       "Available",
		},
		"FailedSuppressed": {
			manifest:        rollingCFManifest("img:0", ""),
			lastRollout:     record("H", d0, app.OutcomeFailed),
			wantUpToDate:    true,
			wantLastRollout: record("H", d0, app.OutcomeFailed),
			wantReady:       "DeploymentFailed",
		},
		"FailedWithRestartPending": {
			mods:            []modifier{withRestartAnnotation("a")},
			manifest:        rollingCFManifest("img:0", ""),
			lastRollout:     record("H", d0, app.OutcomeFailed),
			wantLastRollout: record("H", d0, app.OutcomeFailed),
			wantReady:       "DeploymentFailed",
		},
		"InstancesInPlace": {
			mods: []modifier{func(r *v1alpha1.App) {
				r.Spec.ForProvider.Processes = []v1alpha1.ProcessConfiguration{{Type: ptr.To("web"), Instances: ptr.To(uint(2))}}
			}},
			manifest:        rollingCFManifest("img:1", "  processes:\n  - type: web\n    instances: 1\n"),
			lastRollout:     record("H", d0, app.OutcomeSucceeded),
			wantLastRollout: record("H", d0, app.OutcomeSucceeded),
			wantReady:       "Available",
		},
		"Deploying": {
			manifest:   rollingCFManifest("img:0", ""),
			deployment: func(h string) *v1alpha1.AppDeploymentObservation { return specRollout("ACTIVE", "DEPLOYING", h) },
			deployments: func(m *fake.MockDeployment) {
				m.On("Get", deploymentGUID).Return(activeRollout(rolloutNow.Add(-30*time.Minute), ptr.To(rolloutNow.Add(-2*time.Minute)), ""), nil)
			},
			lastRollout:     record("H", deploymentGUID, app.OutcomeDeploying),
			wantUpToDate:    true,
			wantLastRollout: record("H", deploymentGUID, app.OutcomeDeploying),
			wantReady:       "Deploying",
		},
		"StalledOnError": {
			manifest:   rollingCFManifest("img:0", ""),
			deployment: func(h string) *v1alpha1.AppDeploymentObservation { return specRollout("ACTIVE", "DEPLOYING", h) },
			deployments: func(m *fake.MockDeployment) {
				m.On("Get", deploymentGUID).Return(activeRollout(rolloutNow.Add(-3*time.Minute), ptr.To(rolloutNow.Add(-time.Minute)), "quota"), nil)
			},
			lastRollout:     record("H", deploymentGUID, app.OutcomeDeploying),
			wantUpToDate:    true,
			wantLastRollout: record("H", deploymentGUID, app.OutcomeDeploying),
			wantReady:       "DeploymentStalled",
			wantWrites:      1,
			wantEvents:      []string{"Warning/DeploymentStalled"},
			wantMessage:     "quota",
		},
		"StalledNoProgress": {
			manifest:   rollingCFManifest("img:0", ""),
			deployment: func(h string) *v1alpha1.AppDeploymentObservation { return specRollout("ACTIVE", "DEPLOYING", h) },
			deployments: func(m *fake.MockDeployment) {
				m.On("Get", deploymentGUID).Return(activeRollout(rolloutNow.Add(-11*time.Minute), nil, ""), nil)
			},
			lastRollout:     record("H", deploymentGUID, app.OutcomeDeploying),
			wantUpToDate:    true,
			wantLastRollout: record("H", deploymentGUID, app.OutcomeDeploying),
			wantReady:       "DeploymentStalled",
			wantWrites:      1,
			wantEvents:      []string{"Warning/DeploymentStalled"},
			wantMessage:     stalledNoProgressMsg,
		},
		"RecentHealthcheck": {
			manifest:   rollingCFManifest("img:0", ""),
			deployment: func(h string) *v1alpha1.AppDeploymentObservation { return specRollout("ACTIVE", "DEPLOYING", h) },
			deployments: func(m *fake.MockDeployment) {
				m.On("Get", deploymentGUID).Return(activeRollout(rolloutNow.Add(-30*time.Minute), ptr.To(rolloutNow.Add(-5*time.Minute)), ""), nil)
			},
			lastRollout:     record("H", deploymentGUID, app.OutcomeDeploying),
			wantUpToDate:    true,
			wantLastRollout: record("H", deploymentGUID, app.OutcomeDeploying),
			wantReady:       "Deploying",
		},
		"AlreadyStalled": {
			mods:       []modifier{withConditions(xpv2.Condition{Type: xpv2.TypeReady, Status: "False", Reason: "DeploymentStalled"})},
			manifest:   rollingCFManifest("img:0", ""),
			deployment: func(h string) *v1alpha1.AppDeploymentObservation { return specRollout("ACTIVE", "DEPLOYING", h) },
			deployments: func(m *fake.MockDeployment) {
				m.On("Get", deploymentGUID).Return(activeRollout(rolloutNow.Add(-3*time.Minute), nil, "quota"), nil)
			},
			lastRollout:     record("H", deploymentGUID, app.OutcomeDeploying),
			wantUpToDate:    true,
			wantLastRollout: record("H", deploymentGUID, app.OutcomeDeploying),
			wantReady:       "DeploymentStalled",
		},
		"AlreadyStalledNoProgress": {
			// A later poll leaves the stored condition as it is.
			mods:       []modifier{withConditions(stalledNoProgressCond)},
			manifest:   rollingCFManifest("img:0", ""),
			deployment: func(h string) *v1alpha1.AppDeploymentObservation { return specRollout("ACTIVE", "DEPLOYING", h) },
			deployments: func(m *fake.MockDeployment) {
				m.On("Get", deploymentGUID).Return(activeRollout(rolloutNow.Add(-11*time.Minute), nil, ""), nil)
			},
			now:             rolloutNow.Add(time.Minute),
			lastRollout:     record("H", deploymentGUID, app.OutcomeDeploying),
			wantUpToDate:    true,
			wantLastRollout: record("H", deploymentGUID, app.OutcomeDeploying),
			wantReady:       "DeploymentStalled",
			wantCondition:   &stalledNoProgressCond,
		},
		"StallSaveFails": {
			// The stored condition is restored, not the app state.
			mods:       []modifier{withConditions(deployingCond)},
			manifest:   rollingCFManifest("img:0", ""),
			deployment: func(h string) *v1alpha1.AppDeploymentObservation { return specRollout("ACTIVE", "DEPLOYING", h) },
			deployments: func(m *fake.MockDeployment) {
				m.On("Get", deploymentGUID).Return(activeRollout(rolloutNow.Add(-3*time.Minute), nil, "quota"), nil)
			},
			statusErr:       errBoom,
			wantErr:         "boom",
			lastRollout:     record("H", deploymentGUID, app.OutcomeDeploying),
			wantLastRollout: record("H", deploymentGUID, app.OutcomeDeploying),
			wantReady:       "Deploying",
			wantCondition:   &deployingCond,
			wantWrites:      1,
		},
		"StallSaveFailsNoStoredReady": {
			// Nothing stored to restore: the app state stays, never an empty condition.
			manifest:   rollingCFManifest("img:0", ""),
			deployment: func(h string) *v1alpha1.AppDeploymentObservation { return specRollout("ACTIVE", "DEPLOYING", h) },
			deployments: func(m *fake.MockDeployment) {
				m.On("Get", deploymentGUID).Return(activeRollout(rolloutNow.Add(-3*time.Minute), nil, "quota"), nil)
			},
			statusErr:       errBoom,
			wantErr:         "boom",
			lastRollout:     record("H", deploymentGUID, app.OutcomeDeploying),
			wantLastRollout: record("H", deploymentGUID, app.OutcomeDeploying),
			wantReady:       "Available",
			wantWrites:      1,
		},
		"RestartOnlyFollowsApp": {
			manifest:   matching,
			deployment: func(string) *v1alpha1.AppDeploymentObservation { return trackedDeployment("ACTIVE", "DEPLOYING", "a") },
			deployments: func(m *fake.MockDeployment) {
				m.On("Get", deploymentGUID).Return(activeRollout(rolloutNow.Add(-30*time.Minute), nil, "quota"), nil)
			},
			lastRollout:     record("H", d0, app.OutcomeSucceeded),
			wantUpToDate:    true,
			wantLastRollout: record("H", d0, app.OutcomeSucceeded),
			wantReady:       "Available",
		},
		"ForeignActiveNoBaseline": {
			manifest:   matching,
			deployment: func(string) *v1alpha1.AppDeploymentObservation { return trackedDeployment("ACTIVE", "DEPLOYING", "") },
			deployments: func(m *fake.MockDeployment) {
				m.On("Get", deploymentGUID).Return(activeRollout(rolloutNow.Add(-time.Minute), nil, ""), nil)
			},
			wantUpToDate: true,
			wantReady:    "Available",
		},
		"FinishedRollout": {
			manifest:   matching,
			deployment: func(h string) *v1alpha1.AppDeploymentObservation { return specRollout("ACTIVE", "DEPLOYING", h) },
			deployments: func(m *fake.MockDeployment) {
				m.On("Get", deploymentGUID).Return(cfDeployment("FINALIZED", "DEPLOYED", nil), nil)
			},
			lastRollout:     record("H", deploymentGUID, app.OutcomeDeploying),
			wantUpToDate:    true,
			wantLastRollout: record("H", deploymentGUID, app.OutcomeSucceeded),
			wantReady:       "Available",
			wantWrites:      1,
			wantEvents:      []string{"Normal/DeploymentSucceeded"},
		},
		"DeployingKeepsTime": {
			mods:       []modifier{withConditions(deployingCond)},
			manifest:   rollingCFManifest("img:0", ""),
			deployment: func(h string) *v1alpha1.AppDeploymentObservation { return specRollout("ACTIVE", "DEPLOYING", h) },
			deployments: func(m *fake.MockDeployment) {
				m.On("Get", deploymentGUID).Return(activeRollout(rolloutNow.Add(-30*time.Minute), ptr.To(rolloutNow.Add(-2*time.Minute)), ""), nil)
			},
			lastRollout:     record("H", deploymentGUID, app.OutcomeDeploying),
			wantUpToDate:    true,
			wantLastRollout: record("H", deploymentGUID, app.OutcomeDeploying),
			wantReady:       "Deploying",
			wantCondition:   &deployingCond,
		},
		"FailedKeepsTime": {
			mods:            []modifier{withConditions(failedCond)},
			manifest:        rollingCFManifest("img:0", ""),
			lastRollout:     record("H", d0, app.OutcomeFailed),
			wantUpToDate:    true,
			wantLastRollout: record("H", d0, app.OutcomeFailed),
			wantReady:       "DeploymentFailed",
			wantCondition:   &failedCond,
		},
		"ReasonChangeNewTime": {
			mods:            []modifier{withConditions(deployingCond)},
			manifest:        rollingCFManifest("img:0", ""),
			lastRollout:     record("H", d0, app.OutcomeFailed),
			wantUpToDate:    true,
			wantLastRollout: record("H", d0, app.OutcomeFailed),
			wantReady:       "DeploymentFailed",
			wantNewTime:     true,
		},
		"DeploymentGetErrorKeepsDeploying": {
			// The runtime saves status after an Observe error: it must not say Ready=True mid-rollout.
			mods:       []modifier{withConditions(deployingCond)},
			manifest:   rollingCFManifest("img:0", ""),
			deployment: func(h string) *v1alpha1.AppDeploymentObservation { return specRollout("ACTIVE", "DEPLOYING", h) },
			deployments: func(m *fake.MockDeployment) {
				m.On("Get", deploymentGUID).Return((*cfresource.Deployment)(nil), errBoom)
			},
			wantErr:         "boom",
			lastRollout:     record("H", deploymentGUID, app.OutcomeDeploying),
			wantLastRollout: record("H", deploymentGUID, app.OutcomeDeploying),
			wantReady:       "Deploying",
			wantCondition:   &deployingCond,
		},
		"DeploymentGetErrorNoStoredReady": {
			// Nothing stored to restore: the app state stays, never an empty condition.
			manifest:   rollingCFManifest("img:0", ""),
			deployment: func(h string) *v1alpha1.AppDeploymentObservation { return specRollout("ACTIVE", "DEPLOYING", h) },
			deployments: func(m *fake.MockDeployment) {
				m.On("Get", deploymentGUID).Return((*cfresource.Deployment)(nil), errBoom)
			},
			wantErr:         "boom",
			lastRollout:     record("H", deploymentGUID, app.OutcomeDeploying),
			wantLastRollout: record("H", deploymentGUID, app.OutcomeDeploying),
			wantReady:       "Available",
		},
		"ManifestErrorKeepsDeploying": {
			mods:            []modifier{withConditions(deployingCond)},
			manifestErr:     errBoom,
			deployment:      func(h string) *v1alpha1.AppDeploymentObservation { return specRollout("ACTIVE", "DEPLOYING", h) },
			wantErr:         "boom",
			lastRollout:     record("H", deploymentGUID, app.OutcomeDeploying),
			wantLastRollout: record("H", deploymentGUID, app.OutcomeDeploying),
			wantReady:       "Deploying",
			wantCondition:   &deployingCond,
		},
		"UnparseableManifestKeepsDeploying": {
			mods:            []modifier{withConditions(deployingCond)},
			manifest:        "applications: [",
			deployment:      func(h string) *v1alpha1.AppDeploymentObservation { return specRollout("ACTIVE", "DEPLOYING", h) },
			wantErr:         "yaml",
			lastRollout:     record("H", deploymentGUID, app.OutcomeDeploying),
			wantLastRollout: record("H", deploymentGUID, app.OutcomeDeploying),
			wantReady:       "Deploying",
			wantCondition:   &deployingCond,
		},
		"NoneErrorFollowsApp": {
			// strategy none: Ready follows the app state, as before.
			mods:       []modifier{none, withConditions(deployingCond)},
			manifest:   rollingCFManifest("img:0", ""),
			deployment: func(string) *v1alpha1.AppDeploymentObservation { return trackedDeployment("ACTIVE", "DEPLOYING", "a") },
			deployments: func(m *fake.MockDeployment) {
				m.On("Get", deploymentGUID).Return((*cfresource.Deployment)(nil), errBoom)
			},
			wantErr:   "boom",
			wantReady: "Available",
		},
	}

	for n, tc := range cases {
		t.Run(n, func(t *testing.T) {
			cr := rollingApp(tc.mods...)
			h, err := app.SpecFingerprint(cr.GetUID(), cr.Spec.ForProvider)
			if err != nil {
				t.Fatalf("SpecFingerprint() error: %v", err)
			}
			if tc.lastRollout != nil {
				cr.Status.AtProvider.LastRollout = tc.lastRollout(h)
			}
			if tc.deployment != nil {
				cr.Status.AtProvider.Deployment = tc.deployment(h)
			}

			appMock := &fake.MockApp{}
			appMock.Test(t)
			appMock.On("Get", guid).Return(observedCFApp("STARTED"), nil)
			push := &fake.MockPush{}
			push.Test(t)
			push.On("GenerateManifest", guid).Return(tc.manifest, tc.manifestErr)
			deployments := &fake.MockDeployment{}
			deployments.Test(t)
			if tc.deployments != nil {
				tc.deployments(deployments)
			}
			rec := &fakeRecorder{}
			writes := 0
			now := rolloutNow
			if !tc.now.IsZero() {
				now = tc.now
			}
			c := &external{
				kube: &test.MockClient{
					MockStatusUpdate: func(context.Context, k8s.Object, ...k8s.SubResourceUpdateOption) error {
						writes++
						return tc.statusErr
					},
				},
				client:   &app.Client{AppClient: appMock, PushClient: push, Deployments: deployments},
				recorder: rec,
				nowFn:    func() time.Time { return now },
			}

			obs, err := c.Observe(context.Background(), cr)

			switch {
			case tc.wantErr != "":
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("Observe() error = %v, want containing %q", err, tc.wantErr)
				}
			case err != nil:
				t.Fatalf("Observe() unexpected error: %v", err)
			case obs.ResourceUpToDate != tc.wantUpToDate:
				t.Errorf("Observe() ResourceUpToDate = %v, want %v", obs.ResourceUpToDate, tc.wantUpToDate)
			}
			var want *v1alpha1.AppRolloutObservation
			if tc.wantLastRollout != nil {
				want = tc.wantLastRollout(h)
			}
			if diff := cmp.Diff(want, cr.Status.AtProvider.LastRollout); diff != "" {
				t.Errorf("status.atProvider.lastRollout: -want, +got:\n%s", diff)
			}
			if got := string(cr.GetCondition(xpv2.TypeReady).Reason); got != tc.wantReady {
				t.Errorf("Ready reason = %q, want %q", got, tc.wantReady)
			}
			if tc.wantCondition != nil {
				if diff := cmp.Diff(*tc.wantCondition, cr.GetCondition(xpv2.TypeReady)); diff != "" {
					t.Errorf("Ready condition: -want, +got:\n%s", diff)
				}
			}
			if got := cr.GetCondition(xpv2.TypeReady).LastTransitionTime; tc.wantNewTime && got.Equal(&old) {
				t.Errorf("Ready lastTransitionTime = %v, want a new time", got)
			}
			if writes != tc.wantWrites {
				t.Errorf("status writes = %d, want %d", writes, tc.wantWrites)
			}
			wantEvents := tc.wantEvents
			if wantEvents == nil {
				wantEvents = []string{}
			}
			if diff := cmp.Diff(wantEvents, rec.kinds()); diff != "" {
				t.Errorf("events: -want, +got:\n%s", diff)
			}
			if tc.wantMessage != "" && (len(rec.events) == 0 || !strings.Contains(rec.events[0].Message, tc.wantMessage)) {
				t.Errorf("event message %v does not contain %q", rec.events, tc.wantMessage)
			}
			deployments.AssertExpectations(t)
		})
	}
}

// rolloutMocks records every CF call and status write of an Update in order.
type rolloutMocks struct {
	app         *fake.MockApp
	deployments *fake.MockDeployment
	rollouts    *fake.MockRollout
	calls       []string
}

// on expects method on m and records each call of it.
func (r *rolloutMocks) on(m *mock.Mock, method string, args ...any) *mock.Call {
	return m.On(method, args...).Run(func(mock.Arguments) { r.calls = append(r.calls, method) })
}

func (r *rolloutMocks) list(ds ...*cfresource.Deployment) {
	r.on(&r.deployments.Mock, "List", mock.Anything).Return(ds, nil)
}

func (r *rolloutMocks) applyManifest() {
	r.on(&r.rollouts.Mock, "ApplyManifest", guid, mock.Anything).Return(nil)
}

func (r *rolloutMocks) stage(err error) {
	droplet := "D"
	if err != nil {
		droplet = ""
	}
	r.on(&r.rollouts.Mock, "StageDockerImage", guid, "img:1").Return(droplet, err)
}

// create expects one rolling deployment of droplet stamped with exactly spec and restart.
func (r *rolloutMocks) create(droplet, spec, restart string, err error) {
	want := map[string]*string{}
	if spec != "" {
		want[app.SpecStampAnnotation] = ptr.To(spec)
	}
	if restart != "" {
		want[app.RestartStampAnnotation] = ptr.To(stampA)
	}
	match := mock.MatchedBy(func(c *cfresource.DeploymentCreate) bool {
		got := ""
		if c.Droplet != nil {
			got = c.Droplet.GUID
		}
		return c.Strategy == "rolling" && c.Relationships.App.Data.GUID == guid && got == droplet &&
			c.Metadata != nil && cmp.Equal(want, c.Metadata.Annotations)
	})
	d := cfDeployment("ACTIVE", "DEPLOYING", want)
	if err != nil {
		d = nil
	}
	r.on(&r.deployments.Mock, "Create", match).Return(d, err).Once()
}

func TestUpdateRollout(t *testing.T) {
	const h0, d0 = "0ld5pec", "d0"
	conflict := errors.New("conflict")
	imageChanged := rollingCFManifest("img:0", "")
	matching := rollingCFManifest("img:1", "")
	// CF runs img:1 with env A=0 and B=x; the spec sets A=1 only.
	envChanged := "applications:\n- name: " + name + "\n  docker:\n    image: img:1\n  env:\n    A: \"0\"\n    B: x\n"
	setEnv := func(m *rolloutMocks) {
		m.on(&m.app.Mock, "GetEnvironmentVariables", guid).Return(map[string]*string{"A": ptr.To("0"), "B": ptr.To("x")}, nil)
		m.on(&m.app.Mock, "SetEnvironmentVariables", guid, map[string]*string{"A": ptr.To("1"), "B": nil}).Return(nil, nil)
	}
	stampedH := func(h string) map[string]*string { return map[string]*string{app.SpecStampAnnotation: ptr.To(h)} }
	// The deployment created for spec h and restart, as status records it.
	started := func(restart string) func(h string) *v1alpha1.AppDeploymentObservation {
		return func(h string) *v1alpha1.AppDeploymentObservation {
			d := specRollout("ACTIVE", "DEPLOYING", h)
			d.Restart = restart
			return d
		}
	}
	deferred := func(string) *v1alpha1.AppDeploymentObservation { return trackedDeployment("ACTIVE", "DEPLOYING", "") }

	type rec = func(h string) *v1alpha1.AppRolloutObservation
	record := func(spec, deployment, outcome string) rec {
		return func(h string) *v1alpha1.AppRolloutObservation {
			if spec == "H" {
				spec = h
			}
			return &v1alpha1.AppRolloutObservation{Spec: spec, Deployment: deployment, Outcome: outcome}
		}
	}

	cases := map[string]struct {
		mods        []modifier
		state       string
		manifest    string
		lastRollout rec
		setup       func(m *rolloutMocks, h string)
		statusErrs  map[int]error

		wantErr         string
		wantCalls       []string
		wantLastRollout rec
		wantDeployment  func(h string) *v1alpha1.AppDeploymentObservation
		wantLastHandled string
		wantLastRestart *v1alpha1.AppRestartObservation
		wantEvents      []string
		// Events recorded before each status write, if set.
		wantEventsAtWrites []int
		// Ready reason in memory and at the last status write.
		wantReady string
	}{
		"ImageChange": {
			manifest: imageChanged,
			setup: func(m *rolloutMocks, h string) {
				m.list()
				m.applyManifest()
				m.stage(nil)
				m.create("D", h, "", nil)
			},
			wantCalls:          []string{"List", "status:Pending", "ApplyManifest", "StageDockerImage", "Create", "status:Deploying"},
			wantLastRollout:    record("H", deploymentGUID, app.OutcomeDeploying),
			wantDeployment:     started(""),
			wantEvents:         []string{"Normal/DeploymentStarted"},
			wantReady:          "Deploying",
			wantEventsAtWrites: []int{0, 1},
		},
		"EnvChange": {
			manifest: envChanged,
			setup: func(m *rolloutMocks, h string) {
				m.list()
				m.applyManifest()
				setEnv(m)
				m.create("", h, "", nil)
			},
			wantCalls:       []string{"List", "status:Pending", "ApplyManifest", "GetEnvironmentVariables", "SetEnvironmentVariables", "Create", "status:Deploying"},
			wantLastRollout: record("H", deploymentGUID, app.OutcomeDeploying),
			wantDeployment:  started(""),
			wantEvents:      []string{"Normal/DeploymentStarted"},
			wantReady:       "Deploying",
		},
		"StoppedApp": {
			state:    "STOPPED",
			manifest: imageChanged,
			setup: func(m *rolloutMocks, _ string) {
				m.list()
				m.applyManifest()
				m.stage(nil)
				m.on(&m.rollouts.Mock, "AssignDroplet", guid, "D").Return(nil)
			},
			wantCalls:          []string{"List", "status:Pending", "ApplyManifest", "StageDockerImage", "AssignDroplet", "status:Skipped"},
			wantLastRollout:    record("H", "", app.OutcomeSkipped),
			wantEvents:         []string{"Normal/RolloutSkipped"},
			wantEventsAtWrites: []int{0, 0},
		},
		"StoppedAppWithRestart": {
			mods:     []modifier{withRestartAnnotation("a")},
			state:    "STOPPED",
			manifest: imageChanged,
			setup: func(m *rolloutMocks, _ string) {
				m.list()
				m.applyManifest()
				m.stage(nil)
				m.on(&m.rollouts.Mock, "AssignDroplet", guid, "D").Return(nil)
			},
			wantCalls:       []string{"List", "status:Pending", "ApplyManifest", "StageDockerImage", "AssignDroplet", "status:Skipped"},
			wantLastRollout: record("H", "", app.OutcomeSkipped),
			wantLastHandled: "a",
			wantLastRestart: restartRecord("a", "", app.OutcomeSkipped),
			wantEvents:      []string{"Normal/RolloutSkipped"},
		},
		"InstancesOnly": {
			mods: []modifier{func(r *v1alpha1.App) {
				r.Spec.ForProvider.Processes = []v1alpha1.ProcessConfiguration{{Type: ptr.To("web"), Instances: ptr.To(uint(2))}}
			}},
			manifest:        rollingCFManifest("img:1", "  processes:\n  - type: web\n    instances: 1\n"),
			lastRollout:     record("H", d0, app.OutcomeSucceeded),
			setup:           func(m *rolloutMocks, _ string) { m.applyManifest() },
			wantCalls:       []string{"ApplyManifest"},
			wantLastRollout: record("H", d0, app.OutcomeSucceeded),
		},
		"FailedNoRetry": {
			manifest:        imageChanged,
			lastRollout:     record("H", d0, app.OutcomeFailed),
			wantLastRollout: record("H", d0, app.OutcomeFailed),
		},
		"FailedRetriedByRestart": {
			mods:        []modifier{withRestartAnnotation("a")},
			manifest:    imageChanged,
			lastRollout: record("H", d0, app.OutcomeFailed),
			setup: func(m *rolloutMocks, h string) {
				m.list()
				m.applyManifest()
				m.stage(nil)
				m.create("D", h, "a", nil)
			},
			wantCalls:       []string{"List", "status:Pending", "ApplyManifest", "StageDockerImage", "Create", "status:Deploying"},
			wantLastRollout: record("H", deploymentGUID, app.OutcomeDeploying),
			wantDeployment:  started("a"),
			wantLastHandled: "a",
			wantLastRestart: restartRecord("a", deploymentGUID, app.OutcomeDeploying),
			wantEvents:      []string{"Normal/DeploymentStarted"},
			wantReady:       "Deploying",
		},
		"InterruptedDefers": {
			manifest:           matching,
			lastRollout:        record("H", d0, app.OutcomeInterrupted),
			setup:              func(m *rolloutMocks, _ string) { m.list(cfDeployment("ACTIVE", "DEPLOYING", nil)) },
			wantCalls:          []string{"List", "status:Interrupted"},
			wantLastRollout:    record("H", d0, app.OutcomeInterrupted),
			wantDeployment:     deferred,
			wantEvents:         []string{"Normal/RolloutDeferred"},
			wantEventsAtWrites: []int{0},
		},
		"InterruptedRollsOut": {
			manifest:    matching,
			lastRollout: record("H", d0, app.OutcomeInterrupted),
			setup: func(m *rolloutMocks, h string) {
				m.list(cfDeployment("FINALIZED", "DEPLOYED", nil))
				m.applyManifest()
				m.create("", h, "", nil)
			},
			wantCalls:       []string{"List", "status:Pending", "ApplyManifest", "Create", "status:Deploying"},
			wantLastRollout: record("H", deploymentGUID, app.OutcomeDeploying),
			wantDeployment:  started(""),
			wantEvents:      []string{"Normal/DeploymentStarted"},
			wantReady:       "Deploying",
		},
		"RevertAfterFailed": {
			manifest:    matching,
			lastRollout: record(h0, d0, app.OutcomeFailed),
			setup: func(m *rolloutMocks, h string) {
				m.list()
				m.applyManifest()
				m.create("", h, "", nil)
			},
			wantCalls:       []string{"List", "status:Pending", "ApplyManifest", "Create", "status:Deploying"},
			wantLastRollout: record("H", deploymentGUID, app.OutcomeDeploying),
			wantDeployment:  started(""),
			wantEvents:      []string{"Normal/DeploymentStarted"},
			wantReady:       "Deploying",
		},
		"AdoptPendingBySpecStamp": {
			manifest:        matching,
			lastRollout:     record("H", "", app.OutcomePending),
			setup:           func(m *rolloutMocks, h string) { m.list(cfDeployment("ACTIVE", "DEPLOYING", stampedH(h))) },
			wantCalls:       []string{"List", "status:Deploying"},
			wantLastRollout: record("H", deploymentGUID, app.OutcomeDeploying),
			wantDeployment:  started(""),
		},
		"AdoptFinalBySpecStamp": {
			manifest:        matching,
			lastRollout:     record("H", "", app.OutcomePending),
			setup:           func(m *rolloutMocks, h string) { m.list(cfDeployment("FINALIZED", "DEPLOYED", stampedH(h))) },
			wantCalls:       []string{"List", "status:Succeeded"},
			wantLastRollout: record("H", deploymentGUID, app.OutcomeSucceeded),
			wantDeployment: func(h string) *v1alpha1.AppDeploymentObservation {
				return specRollout("FINALIZED", "DEPLOYED", h)
			},
			wantEvents:         []string{"Normal/DeploymentSucceeded"},
			wantEventsAtWrites: []int{0},
		},
		"NoAdoptWithoutPending": {
			manifest:        imageChanged,
			lastRollout:     record(h0, d0, app.OutcomeSucceeded),
			setup:           func(m *rolloutMocks, h string) { m.list(cfDeployment("ACTIVE", "DEPLOYING", stampedH(h))) },
			wantCalls:       []string{"List", "status:Succeeded"},
			wantLastRollout: record(h0, d0, app.OutcomeSucceeded),
			wantDeployment:  deferred,
			wantEvents:      []string{"Normal/RolloutDeferred"},
		},
		"PendingWriteFails": {
			// Undone, so the runtime's write-back cannot record a rollout that never started.
			manifest:   imageChanged,
			setup:      func(m *rolloutMocks, _ string) { m.list() },
			statusErrs: map[int]error{1: conflict},
			wantErr:    "conflict",
			wantCalls:  []string{"List", "status:Pending"},
		},
		"StageErrorKeepsPending": {
			manifest: imageChanged,
			setup: func(m *rolloutMocks, _ string) {
				m.list()
				m.applyManifest()
				m.stage(errBoom)
			},
			wantErr:         "boom",
			wantCalls:       []string{"List", "status:Pending", "ApplyManifest", "StageDockerImage"},
			wantLastRollout: record("H", "", app.OutcomePending),
		},
		"CreateErrorKeepsPending": {
			mods:     []modifier{withConditions(xpv2.Available())},
			manifest: imageChanged,
			setup: func(m *rolloutMocks, h string) {
				m.list()
				m.applyManifest()
				m.stage(nil)
				m.create("D", h, "", errBoom)
			},
			wantErr:         "boom",
			wantCalls:       []string{"List", "status:Pending", "ApplyManifest", "StageDockerImage", "Create"},
			wantLastRollout: record("H", "", app.OutcomePending),
			wantReady:       "Available",
		},
		"StatusWriteAfterCreateFails": {
			// Kept: recovery adopts the deployment by its spec stamp.
			manifest: imageChanged,
			setup: func(m *rolloutMocks, h string) {
				m.list()
				m.applyManifest()
				m.stage(nil)
				m.create("D", h, "", nil)
			},
			statusErrs:      map[int]error{2: conflict},
			wantErr:         "conflict",
			wantCalls:       []string{"List", "status:Pending", "ApplyManifest", "StageDockerImage", "Create", "status:Deploying"},
			wantLastRollout: record("H", deploymentGUID, app.OutcomeDeploying),
			wantDeployment:  started(""),
			wantEvents:      []string{"Normal/DeploymentStarted"},
			wantReady:       "Deploying",
		},
		"NotDockerApp": {
			manifest:  "applications:\n- name: " + name + "\n  env:\n    A: \"1\"\n",
			setup:     func(m *rolloutMocks, _ string) { m.list() },
			wantErr:   errUpdateResource + ": " + errNotDockerApp,
			wantCalls: []string{"List"},
		},
		"NameAndEnv": {
			mods:     []modifier{func(r *v1alpha1.App) { r.Spec.ForProvider.Name = "my-app-2" }},
			manifest: envChanged,
			setup: func(m *rolloutMocks, h string) {
				m.list()
				m.on(&m.app.Mock, "Update", guid).Return(observedCFApp("STARTED"), nil).Once()
				m.applyManifest()
				setEnv(m)
				m.create("", h, "", nil)
			},
			wantCalls:       []string{"List", "Update", "status:Pending", "ApplyManifest", "GetEnvironmentVariables", "SetEnvironmentVariables", "Create", "status:Deploying"},
			wantLastRollout: record("H", deploymentGUID, app.OutcomeDeploying),
			wantDeployment:  started(""),
			wantEvents:      []string{"Normal/DeploymentStarted"},
			wantReady:       "Deploying",
		},
		"RestartOnly": {
			mods:        []modifier{withRestartAnnotation("a"), withConditions(xpv2.Available())},
			manifest:    matching,
			lastRollout: record("H", d0, app.OutcomeSucceeded),
			setup: func(m *rolloutMocks, _ string) {
				m.list()
				m.create("", "", "a", nil)
			},
			wantCalls:       []string{"List", "Create", "status:Succeeded"},
			wantLastRollout: record("H", d0, app.OutcomeSucceeded),
			wantDeployment:  func(string) *v1alpha1.AppDeploymentObservation { return trackedDeployment("ACTIVE", "DEPLOYING", "a") },
			wantLastHandled: "a",
			wantLastRestart: restartRecord("a", deploymentGUID, app.OutcomeDeploying),
			wantEvents:      []string{"Normal/DeploymentStarted"},
			wantReady:       "Available",
		},
	}

	for n, tc := range cases {
		t.Run(n, func(t *testing.T) {
			state := tc.state
			if state == "" {
				state = "STARTED"
			}
			cr := rollingApp(append([]modifier{observedStatus(state), withAppManifest(tc.manifest)}, tc.mods...)...)
			h, err := app.SpecFingerprint(cr.GetUID(), cr.Spec.ForProvider)
			if err != nil {
				t.Fatalf("SpecFingerprint() error: %v", err)
			}
			if tc.lastRollout != nil {
				cr.Status.AtProvider.LastRollout = tc.lastRollout(h)
			}

			m := &rolloutMocks{app: &fake.MockApp{}, deployments: &fake.MockDeployment{}, rollouts: &fake.MockRollout{}}
			m.app.Test(t)
			m.deployments.Test(t)
			m.rollouts.Test(t)
			if tc.setup != nil {
				tc.setup(m, h)
			}
			rec := &fakeRecorder{}
			var eventsAtWrites []int
			var writtenReady *xpv2.Condition
			c := &external{
				kube: &test.MockClient{
					MockStatusUpdate: func(_ context.Context, obj k8s.Object, _ ...k8s.SubResourceUpdateOption) error {
						outcome := ""
						if r := obj.(*v1alpha1.App).Status.AtProvider.LastRollout; r != nil {
							outcome = r.Outcome
						}
						m.calls = append(m.calls, "status:"+outcome)
						eventsAtWrites = append(eventsAtWrites, len(rec.events))
						writtenReady = ptr.To(obj.(*v1alpha1.App).GetCondition(xpv2.TypeReady))
						return tc.statusErrs[len(eventsAtWrites)]
					},
				},
				client:   &app.Client{AppClient: m.app, Deployments: m.deployments, Rollouts: m.rollouts},
				recorder: rec,
			}

			_, err = c.Update(context.Background(), cr)

			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("Update() error = %v, want containing %q", err, tc.wantErr)
				}
			} else if err != nil {
				t.Fatalf("Update() unexpected error: %v", err)
			}
			if diff := cmp.Diff(tc.wantCalls, m.calls, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("calls: -want, +got:\n%s", diff)
			}
			var wantRollout *v1alpha1.AppRolloutObservation
			if tc.wantLastRollout != nil {
				wantRollout = tc.wantLastRollout(h)
			}
			if diff := cmp.Diff(wantRollout, cr.Status.AtProvider.LastRollout); diff != "" {
				t.Errorf("status.atProvider.lastRollout: -want, +got:\n%s", diff)
			}
			var wantDeployment *v1alpha1.AppDeploymentObservation
			if tc.wantDeployment != nil {
				wantDeployment = tc.wantDeployment(h)
			}
			if diff := cmp.Diff(wantDeployment, cr.Status.AtProvider.Deployment); diff != "" {
				t.Errorf("status.atProvider.deployment: -want, +got:\n%s", diff)
			}
			if got := cr.Status.AtProvider.LastHandledRestart; got != tc.wantLastHandled {
				t.Errorf("status.atProvider.lastHandledRestart = %q, want %q", got, tc.wantLastHandled)
			}
			if diff := cmp.Diff(tc.wantLastRestart, cr.Status.AtProvider.LastRestart); diff != "" {
				t.Errorf("status.atProvider.lastRestart: -want, +got:\n%s", diff)
			}
			if diff := cmp.Diff(tc.wantEvents, rec.kinds(), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("events: -want, +got:\n%s", diff)
			}
			if tc.wantEventsAtWrites != nil {
				if diff := cmp.Diff(tc.wantEventsAtWrites, eventsAtWrites); diff != "" {
					t.Errorf("events recorded before each status write: -want, +got:\n%s", diff)
				}
			}
			ready := cr.GetCondition(xpv2.TypeReady)
			if string(ready.Reason) != tc.wantReady {
				t.Errorf("Ready reason = %q, want %q", ready.Reason, tc.wantReady)
			}
			if writtenReady != nil && string(writtenReady.Reason) != tc.wantReady {
				t.Errorf("written Ready reason = %q, want %q", writtenReady.Reason, tc.wantReady)
			}
			if wantMsg := "rolling deployment " + deploymentGUID + " is rolling out the spec"; tc.wantReady == "Deploying" && ready.Message != wantMsg {
				t.Errorf("Ready message = %q, want %q", ready.Message, wantMsg)
			}
			m.app.AssertExpectations(t)
			m.deployments.AssertExpectations(t)
			m.rollouts.AssertExpectations(t)
		})
	}
}

func TestStalled(t *testing.T) {
	ts := func(d time.Duration) *string { return ptr.To(rolloutNow.Add(d).Format(time.RFC3339)) }
	cases := map[string]struct {
		d    *v1alpha1.AppDeploymentObservation
		want bool
	}{
		"Error":                {d: &v1alpha1.AppDeploymentObservation{CreatedAt: ts(-time.Minute), Error: "quota"}, want: true},
		"Recent":               {d: &v1alpha1.AppDeploymentObservation{CreatedAt: ts(-9 * time.Minute)}},
		"Old":                  {d: &v1alpha1.AppDeploymentObservation{CreatedAt: ts(-11 * time.Minute)}, want: true},
		"RecentHealthcheck":    {d: &v1alpha1.AppDeploymentObservation{CreatedAt: ts(-time.Hour), LastSuccessfulHealthcheck: ts(-time.Minute)}},
		"OldHealthcheck":       {d: &v1alpha1.AppDeploymentObservation{CreatedAt: ts(-time.Hour), LastSuccessfulHealthcheck: ts(-11 * time.Minute)}, want: true},
		"NoTimes":              {d: &v1alpha1.AppDeploymentObservation{}},
		"UnparseableCreatedAt": {d: &v1alpha1.AppDeploymentObservation{CreatedAt: ptr.To("yesterday")}},
		"UnparseableIgnored":   {d: &v1alpha1.AppDeploymentObservation{CreatedAt: ptr.To("yesterday"), LastSuccessfulHealthcheck: ts(-11 * time.Minute)}, want: true},
		"BothUnparseable":      {d: &v1alpha1.AppDeploymentObservation{CreatedAt: ptr.To("x"), LastSuccessfulHealthcheck: ptr.To("y")}},
	}
	for n, tc := range cases {
		t.Run(n, func(t *testing.T) {
			if got := stalled(tc.d, rolloutNow); got != tc.want {
				t.Errorf("stalled() = %v, want %v", got, tc.want)
			}
		})
	}
}
