package app

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/cloudfoundry/go-cfclient/v3/client"
	"github.com/cloudfoundry/go-cfclient/v3/resource"
	"github.com/google/go-cmp/cmp"
	"github.com/stretchr/testify/mock"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/SAP/crossplane-provider-cloudfoundry/apis/resources/v1alpha1"
	"github.com/SAP/crossplane-provider-cloudfoundry/internal/clients/fake"
)

func TestPendingRestart(t *testing.T) {
	cases := map[string]struct {
		annotations map[string]string
		lastHandled string
		wantValue   string
		wantPending bool
	}{
		"NilAnnotations":    {annotations: nil},
		"AnnotationAbsent":  {annotations: map[string]string{"other": "x"}},
		"EmptyValue":        {annotations: map[string]string{"app.cloudfoundry.crossplane.io/restart": ""}},
		"NewValue":          {annotations: map[string]string{"app.cloudfoundry.crossplane.io/restart": "a"}, wantValue: "a", wantPending: true},
		"AlreadyHandled":    {annotations: map[string]string{"app.cloudfoundry.crossplane.io/restart": "a"}, lastHandled: "a"},
		"ReturnToOldValue":  {annotations: map[string]string{"app.cloudfoundry.crossplane.io/restart": "a"}, lastHandled: "b", wantValue: "a", wantPending: true},
		"WhitespaceIsValue": {annotations: map[string]string{"app.cloudfoundry.crossplane.io/restart": " "}, wantValue: " ", wantPending: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cr := &v1alpha1.App{ObjectMeta: metav1.ObjectMeta{Annotations: tc.annotations}}
			cr.Status.AtProvider.LastHandledRestart = tc.lastHandled

			value, pending := PendingRestart(cr)
			if value != tc.wantValue || pending != tc.wantPending {
				t.Errorf("PendingRestart() = (%q, %t), want (%q, %t)", value, pending, tc.wantValue, tc.wantPending)
			}
		})
	}
}

func TestRestartStamp(t *testing.T) {
	// sha256("a"), computed independently.
	if got := RestartStamp("a"); got != "ca978112ca1bbdcafac231b39a23dc4da786eff8147c4e72b9807785afee48bb" {
		t.Errorf("RestartStamp(a) = %q", got)
	}
	long := RestartStamp(strings.Repeat("ä", 10000))
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(long) {
		t.Errorf("RestartStamp(long) = %q, want 64 lowercase hex chars", long)
	}
}

func TestIsRestartDeployment(t *testing.T) {
	stamped := func(value string) *resource.Deployment {
		return &resource.Deployment{Metadata: &resource.Metadata{Annotations: map[string]*string{
			"cloudfoundry.crossplane.io/restart-sha256": ptr.To(value),
		}}}
	}
	cases := map[string]struct {
		d    *resource.Deployment
		want bool
	}{
		"NilMetadata":   {d: &resource.Deployment{}, want: false},
		"NilStampValue": {d: &resource.Deployment{Metadata: &resource.Metadata{Annotations: map[string]*string{"cloudfoundry.crossplane.io/restart-sha256": nil}}}, want: false},
		"OtherValue":    {d: stamped("3e23e8160039594a33894f6564e1b1348bbd7a0088d42c4acb73eeaed59c009d"), want: false}, // sha256("b")
		"SameValue":     {d: stamped("ca978112ca1bbdcafac231b39a23dc4da786eff8147c4e72b9807785afee48bb"), want: true},  // sha256("a")
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := IsRestartDeployment(tc.d, "a"); got != tc.want {
				t.Errorf("IsRestartDeployment() = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestLatestDeployment(t *testing.T) {
	latest := &resource.Deployment{Resource: resource.Resource{GUID: "d1"}}
	errBoom := errors.New("boom")
	isLatestQuery := mock.MatchedBy(func(o *client.DeploymentListOptions) bool {
		return cmp.Equal(o.AppGUIDs.Values, []string{testAppGUID}) && len(o.StatusValues.Values) == 0 &&
			o.OrderBy == "-created_at" && o.PerPage == 1
	})
	cases := map[string]struct {
		result  []*resource.Deployment
		listErr error
		want    *resource.Deployment
		wantErr error
	}{
		"None":    {result: []*resource.Deployment{}},
		"One":     {result: []*resource.Deployment{latest}, want: latest},
		"ListErr": {result: nil, listErr: errBoom, wantErr: errBoom},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			m := &fake.MockDeployment{}
			m.On("List", isLatestQuery).Return(tc.result, tc.listErr)
			c := &Client{Deployments: m}

			got, err := c.LatestDeployment(context.Background(), testAppGUID)
			if !errors.Is(err, tc.wantErr) {
				t.Errorf("LatestDeployment() error = %v, want %v", err, tc.wantErr)
			}
			if got != tc.want {
				t.Errorf("LatestDeployment() = %v, want %v", got, tc.want)
			}
			m.AssertExpectations(t)
		})
	}
}

func TestIsRolling(t *testing.T) {
	cases := map[string]struct {
		strategy *string
		want     bool
	}{
		"Unset":   {strategy: nil, want: false},
		"None":    {strategy: ptr.To("none"), want: false},
		"Rolling": {strategy: ptr.To("rolling"), want: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := IsRolling(v1alpha1.AppParameters{Strategy: tc.strategy}); got != tc.want {
				t.Errorf("IsRolling() = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestIsSpecDeployment(t *testing.T) {
	stamped := func(value string) *resource.Deployment {
		return &resource.Deployment{Metadata: &resource.Metadata{Annotations: map[string]*string{
			"cloudfoundry.crossplane.io/spec-sha256": ptr.To(value),
		}}}
	}
	cases := map[string]struct {
		d    *resource.Deployment
		want bool
	}{
		"NilMetadata": {d: &resource.Deployment{}, want: false},
		"OtherSpec":   {d: stamped("other"), want: false},
		"SameSpec":    {d: stamped("h"), want: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := IsSpecDeployment(tc.d, "h"); got != tc.want {
				t.Errorf("IsSpecDeployment() = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestNewDeploymentObservation(t *testing.T) {
	created := time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC)
	d := &resource.Deployment{
		Resource: resource.Resource{GUID: "d1", CreatedAt: created},
		Strategy: "rolling",
		Status: resource.DeploymentStatus{Value: "ACTIVE", Reason: "DEPLOYING", Details: &resource.DeploymentStatusDetails{
			LastSuccessfulHealthcheck: ptr.To(created.Add(time.Minute)),
			Error:                     "quota",
		}},
	}
	want := &v1alpha1.AppDeploymentObservation{
		GUID:                      "d1",
		Strategy:                  "rolling",
		State:                     "ACTIVE",
		Reason:                    "DEPLOYING",
		CreatedAt:                 ptr.To("2026-11-17T10:00:00Z"),
		LastSuccessfulHealthcheck: ptr.To("2026-11-17T10:01:00Z"),
		Error:                     "quota",
		Spec:                      "h",
		Restart:                   "v",
	}
	if diff := cmp.Diff(want, NewDeploymentObservation(d, "h", "v")); diff != "" {
		t.Errorf("NewDeploymentObservation(): -want, +got:\n%s", diff)
	}
}

func TestStartRollingDeployment(t *testing.T) {
	restartStamp := RestartStamp("v")
	cases := map[string]struct {
		droplet, spec, restart string
		wantDroplet            *resource.Relationship
		wantAnnotations        map[string]*string
	}{
		"Restart": {
			restart:         "v",
			wantAnnotations: map[string]*string{"cloudfoundry.crossplane.io/restart-sha256": ptr.To(restartStamp)},
		},
		"SpecWithDroplet": {
			droplet:         "D",
			spec:            "h",
			wantDroplet:     &resource.Relationship{GUID: "D"},
			wantAnnotations: map[string]*string{"cloudfoundry.crossplane.io/spec-sha256": ptr.To("h")},
		},
		"SpecAndRestart": {
			spec:    "h",
			restart: "v",
			wantAnnotations: map[string]*string{
				"cloudfoundry.crossplane.io/spec-sha256":    ptr.To("h"),
				"cloudfoundry.crossplane.io/restart-sha256": ptr.To(restartStamp),
			},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			created := &resource.Deployment{Resource: resource.Resource{GUID: "d1"}}
			m := &fake.MockDeployment{}
			m.On("Create", mock.MatchedBy(func(r *resource.DeploymentCreate) bool {
				return r.Relationships.App.Data.GUID == testAppGUID && r.Strategy == "rolling" &&
					r.Revision == nil && r.Options == nil &&
					cmp.Equal(tc.wantDroplet, r.Droplet) &&
					r.Metadata != nil && cmp.Equal(tc.wantAnnotations, r.Metadata.Annotations)
			})).Return(created, nil)
			c := &Client{Deployments: m}

			got, err := c.StartRollingDeployment(context.Background(), testAppGUID, tc.droplet, tc.spec, tc.restart)
			if err != nil || got != created {
				t.Errorf("StartRollingDeployment() = (%v, %v), want (%v, nil)", got, err, created)
			}
			m.AssertExpectations(t)
		})
	}
}

func TestStartRollingDeploymentError(t *testing.T) {
	errBoom := errors.New("boom")
	m := &fake.MockDeployment{}
	m.On("Create", mock.Anything).Return((*resource.Deployment)(nil), errBoom)
	c := &Client{Deployments: m}

	if _, err := c.StartRollingDeployment(context.Background(), testAppGUID, "", "", "a"); !errors.Is(err, errBoom) {
		t.Errorf("StartRollingDeployment() error = %v, want %v", err, errBoom)
	}
}

func TestRolloutOutcome(t *testing.T) {
	cases := map[string]string{
		"DEPLOYED":   "Succeeded",
		"CANCELED":   "Failed",
		"SUPERSEDED": "Interrupted",
		"NOT_FOUND":  "Interrupted",
		"DEGENERATE": "Failed",
	}
	for reason, want := range cases {
		t.Run(reason, func(t *testing.T) {
			if got := RolloutOutcome(reason); got != want {
				t.Errorf("RolloutOutcome(%q) = %q, want %q", reason, got, want)
			}
		})
	}
}

func TestRestartOutcome(t *testing.T) {
	cases := map[string]string{
		"DEPLOYED":  "Succeeded",
		"CANCELED":  "Failed",
		"NOT_FOUND": "Failed",
	}
	for reason, want := range cases {
		t.Run(reason, func(t *testing.T) {
			if got := RestartOutcome(reason); got != want {
				t.Errorf("RestartOutcome(%q) = %q, want %q", reason, got, want)
			}
		})
	}
}

func TestRolloutSettled(t *testing.T) {
	cases := map[string]struct {
		r    *v1alpha1.AppRolloutObservation
		want bool
	}{
		"Nil":         {r: nil, want: true},
		"Succeeded":   {r: &v1alpha1.AppRolloutObservation{Outcome: "Succeeded"}, want: true},
		"Skipped":     {r: &v1alpha1.AppRolloutObservation{Outcome: "Skipped"}, want: true},
		"Baseline":    {r: &v1alpha1.AppRolloutObservation{Outcome: "Baseline"}, want: true},
		"Pending":     {r: &v1alpha1.AppRolloutObservation{Outcome: "Pending"}, want: false},
		"Deploying":   {r: &v1alpha1.AppRolloutObservation{Outcome: "Deploying"}, want: false},
		"Failed":      {r: &v1alpha1.AppRolloutObservation{Outcome: "Failed"}, want: false},
		"Interrupted": {r: &v1alpha1.AppRolloutObservation{Outcome: "Interrupted"}, want: false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := RolloutSettled(tc.r); got != tc.want {
				t.Errorf("RolloutSettled() = %t, want %t", got, tc.want)
			}
		})
	}
}
