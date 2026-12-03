package app

import (
	"context"
	"fmt"
	"time"

	"github.com/crossplane/crossplane-runtime/v2/pkg/event"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"github.com/pkg/errors"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/SAP/crossplane-provider-cloudfoundry/apis/resources/v1alpha1"
	"github.com/SAP/crossplane-provider-cloudfoundry/internal/clients/app"
)

// stallTimeout is how long a spec rollout may go without progress before it counts as stalled.
const stallTimeout = 10 * time.Minute

const (
	reasonRolloutSkipped    event.Reason = "RolloutSkipped"
	reasonDeploymentStalled event.Reason = "DeploymentStalled"
)

// Ready=False reasons of a rolling App.
const (
	conditionDeploying xpv2.ConditionReason = "Deploying"
	conditionStalled   xpv2.ConditionReason = "DeploymentStalled"
	conditionFailed    xpv2.ConditionReason = "DeploymentFailed"
)

var errSpecFingerprint = "Cannot compute spec fingerprint of " + resourceKind

// observeRollout reports whether a rolling App is up to date and sets the
// Ready condition of an active, stalled or failed rollout. A spec that CF
// already runs is recorded as a baseline.
func (c *external) observeRollout(ctx context.Context, cr *v1alpha1.App, changes *app.ChangeDetection, prevReady xpv2.Condition) (bool, error) {
	if err := c.observeDeployment(ctx, cr); err != nil {
		return false, err
	}
	at := &cr.Status.AtProvider
	if d := at.Deployment; app.DeploymentActive(d) && d.Spec != "" {
		return true, c.observeActiveRollout(ctx, cr, prevReady)
	}

	h, err := app.SpecFingerprint(cr.GetUID(), cr.Spec.ForProvider)
	if err != nil {
		return false, errors.Wrap(err, errSpecFingerprint)
	}
	recordBaseline(at, changes, h)
	if r := at.LastRollout; rolloutFailed(r, h) {
		setReady(cr, prevReady, conditionFailed, fmt.Sprintf("rolling deployment %s of the spec failed; change the spec or set the restart annotation to retry", r.Deployment))
	}
	if app.DeploymentActive(at.Deployment) {
		return true, nil
	}
	return rolloutUpToDate(cr, changes, h), nil
}

// recordBaseline records spec h as a baseline when CF already runs it: no
// deployment is active, the rollout fields match, and the last rollout of
// another spec is settled.
func recordBaseline(at *v1alpha1.AppObservation, changes *app.ChangeDetection, h string) {
	if app.DeploymentActive(at.Deployment) || changes.NeedsRollout() || !app.RolloutSettled(at.LastRollout) {
		return
	}
	if at.LastRollout != nil && at.LastRollout.Spec == h {
		return
	}
	at.LastRollout = &v1alpha1.AppRolloutObservation{Spec: h, Outcome: app.OutcomeBaseline}
}

// rolloutUpToDate reports whether no restart is pending, the in-place fields
// match, and spec h either failed to roll out (no automatic retry) or matches
// CF after a settled rollout.
func rolloutUpToDate(cr *v1alpha1.App, changes *app.ChangeDetection, h string) bool {
	if _, pending := app.PendingRestart(cr); pending || changes.InPlace() {
		return false
	}
	r := cr.Status.AtProvider.LastRollout
	if rolloutFailed(r, h) {
		return true
	}
	return !changes.NeedsRollout() && r != nil && r.Spec == h && app.RolloutSettled(r)
}

// observeActiveRollout sets Ready=False while the tracked spec rollout runs.
// Entering DeploymentStalled saves status, then emits one Warning. The
// messages do not depend on the current time, so a later poll leaves the
// condition unchanged.
func (c *external) observeActiveRollout(ctx context.Context, cr *v1alpha1.App, prevReady xpv2.Condition) error {
	d := cr.Status.AtProvider.Deployment
	if !stalled(d, c.now()) {
		setDeploying(cr, prevReady, d.GUID)
		return nil
	}

	why := d.Error
	if why == "" {
		last, _ := lastProgress(d)
		why = "no progress since " + last.UTC().Format(time.RFC3339)
	}
	msg := fmt.Sprintf("rolling deployment %s is stalled: %s", d.GUID, why)
	if prevReady.Reason == conditionStalled {
		setReady(cr, prevReady, conditionStalled, msg)
		return nil
	}
	observed := cr.GetCondition(xpv2.TypeReady)
	setReady(cr, prevReady, conditionStalled, msg)
	if err := c.persistStatus(ctx, cr); err != nil {
		// Not DeploymentStalled, so the next Observe enters it and emits again.
		// A reasonless prevReady is GetCondition's placeholder: nothing stored.
		if prevReady.Reason != "" {
			observed = prevReady
		}
		cr.SetConditions(observed)
		return err
	}
	c.emit(cr, event.Warning(reasonDeploymentStalled, errors.New(msg)))
	return nil
}

// setDeploying sets Ready=False while spec rollout deployment guid runs; it
// keeps the transition time while prev already had reason Deploying.
func setDeploying(cr *v1alpha1.App, prev xpv2.Condition, guid string) {
	setReady(cr, prev, conditionDeploying, fmt.Sprintf("rolling deployment %s is rolling out the spec", guid))
}

// rolloutFailed reports whether the rollout of spec h ended as Failed.
func rolloutFailed(r *v1alpha1.AppRolloutObservation, h string) bool {
	return r != nil && r.Spec == h && r.Outcome == app.OutcomeFailed
}

// setReady sets Ready=False with reason; it keeps the transition time while
// prev already had that reason.
func setReady(cr *v1alpha1.App, prev xpv2.Condition, reason xpv2.ConditionReason, msg string) {
	c := readyFalse(reason, msg)
	if prev.Reason == reason {
		c.LastTransitionTime = prev.LastTransitionTime
	}
	cr.SetConditions(c)
}

// readyFalse returns a Ready=False condition.
func readyFalse(reason xpv2.ConditionReason, msg string) xpv2.Condition {
	return xpv2.Condition{Type: xpv2.TypeReady, Status: corev1.ConditionFalse, Reason: reason, Message: msg, LastTransitionTime: metav1.Now()}
}

// stalled reports whether d reported an error or made no progress for longer
// than stallTimeout. Unparseable times never stall.
func stalled(d *v1alpha1.AppDeploymentObservation, now time.Time) bool {
	if d.Error != "" {
		return true
	}
	last, ok := lastProgress(d)
	return ok && now.Sub(last) > stallTimeout
}

// lastProgress returns the latest of d's createdAt and lastSuccessfulHealthcheck
// that parse as RFC3339; ok is false if neither does.
func lastProgress(d *v1alpha1.AppDeploymentObservation) (last time.Time, ok bool) {
	for _, s := range []*string{d.CreatedAt, d.LastSuccessfulHealthcheck} {
		t, err := time.Parse(time.RFC3339, ptr.Deref(s, ""))
		if err != nil {
			continue
		}
		if !ok || t.After(last) {
			last, ok = t, true
		}
	}
	return last, ok
}

// updateRollout implements spec § Update: recovery, name and metadata, then
// a rollout, an in-place instance change, or a pending restart.
func (c *external) updateRollout(ctx context.Context, cr *v1alpha1.App, guid string, changes *app.ChangeDetection) error {
	h, err := app.SpecFingerprint(cr.GetUID(), cr.Spec.ForProvider)
	if err != nil {
		return errors.Wrap(err, errSpecFingerprint)
	}
	restart, pending := app.PendingRestart(cr)
	needed := rolloutNeeded(cr.Status.AtProvider, h, changes, pending)
	w := work{restart: restart}
	if needed {
		w.spec = h
	}
	// An instance count change alone skips recovery: CF rejects the scale
	// during a foreign deployment, and Update retries with backoff.
	if needed || pending {
		if handled, err := c.recoverDeployment(ctx, cr, w); err != nil || handled {
			return err
		}
	}
	if err := c.updateNameAndMetadata(ctx, cr, guid, changes); err != nil {
		return err
	}
	if needed {
		return c.startRollout(ctx, cr, guid, w, changes)
	}
	return c.updateWithoutRollout(ctx, cr, guid, changes, restart, pending)
}

// updateNameAndMetadata updates the app's name and metadata in place.
func (c *external) updateNameAndMetadata(ctx context.Context, cr *v1alpha1.App, guid string, changes *app.ChangeDetection) error {
	if !changes.HasField("name") && !changes.HasField("metadata") {
		return nil
	}
	_, err := c.client.Update(ctx, guid, cr, cr.Spec.ForProvider)
	return errors.Wrap(err, errUpdateResource)
}

// updateWithoutRollout applies an instance count change in place, else
// starts a pending restart.
func (c *external) updateWithoutRollout(ctx context.Context, cr *v1alpha1.App, guid string, changes *app.ChangeDetection, restart string, pending bool) error {
	switch {
	case changes.HasField("instances"):
		creds, err := getDockerCredential(ctx, c.kube, cr.Spec.ForProvider)
		if err != nil {
			return errors.Wrap(err, errSecret)
		}
		return errors.Wrap(c.client.ApplySpec(ctx, guid, cr.Spec.ForProvider, creds), errUpdateResource)
	case pending:
		return c.startRestart(ctx, cr, restart)
	}
	return nil
}

// rolloutNeeded reports whether spec h must roll out. It is not needed after
// spec h failed and no restart is pending (no automatic retry), or when the
// rollout fields match and the last rollout is settled.
func rolloutNeeded(at v1alpha1.AppObservation, h string, changes *app.ChangeDetection, pending bool) bool {
	if rolloutFailed(at.LastRollout, h) && !pending {
		return false
	}
	return changes.NeedsRollout() || !app.RolloutSettled(at.LastRollout)
}

// startRollout implements spec § Update step 3: record the rollout as
// Pending, apply the spec, stage a changed image, then start a rolling
// deployment carrying w, or skip it on a stopped app.
func (c *external) startRollout(ctx context.Context, cr *v1alpha1.App, guid string, w work, changes *app.ChangeDetection) error {
	creds, err := c.rolloutCredentials(ctx, cr, changes)
	if err != nil {
		return err
	}
	if err := c.persistRolloutPending(ctx, cr, w.spec); err != nil {
		return err
	}
	if err := c.client.ApplySpec(ctx, guid, cr.Spec.ForProvider, creds); err != nil {
		return errors.Wrap(err, errUpdateResource)
	}
	if changes.HasField("environment") {
		if err := c.setEnvVars(ctx, guid, cr); err != nil {
			return err
		}
	}
	droplet := ""
	if changes.HasField("docker_image") {
		if droplet, err = c.client.Rollouts.StageDockerImage(ctx, guid, cr.Spec.ForProvider.Docker.Image, creds); err != nil {
			return errors.Wrap(err, errUpdateResource)
		}
	}
	if cr.Status.AtProvider.State == "STOPPED" {
		return c.skipRollout(ctx, cr, guid, w, droplet)
	}
	return c.startDeployment(ctx, cr, guid, w, droplet)
}

// rolloutCredentials refuses a changed image on an app that is not a docker
// app and resolves the registry credentials, which the manifest needs.
func (c *external) rolloutCredentials(ctx context.Context, cr *v1alpha1.App, changes *app.ChangeDetection) (*app.DockerCredentials, error) {
	if changes.HasField("docker_image") {
		if err := requireDockerApp(cr.Status.AtProvider); err != nil {
			return nil, err
		}
	}
	creds, err := getDockerCredential(ctx, c.kube, cr.Spec.ForProvider)
	return creds, errors.Wrap(err, errSecret)
}

// persistRolloutPending saves lastRollout = {h, "", Pending} before any CF
// write. A failed save restores lastRollout, so the runtime's write-back
// cannot record a rollout that never started.
func (c *external) persistRolloutPending(ctx context.Context, cr *v1alpha1.App, h string) error {
	prev := cr.Status.AtProvider.LastRollout
	cr.Status.AtProvider.LastRollout = &v1alpha1.AppRolloutObservation{Spec: h, Outcome: app.OutcomePending}
	if err := c.persistStatus(ctx, cr); err != nil {
		cr.Status.AtProvider.LastRollout = prev
		return err
	}
	return nil
}

// skipRollout assigns droplet, if one was built, to a stopped app instead of
// deploying it, because CF would start every instance. A pending restart is
// skipped with it.
func (c *external) skipRollout(ctx context.Context, cr *v1alpha1.App, guid string, w work, droplet string) error {
	if droplet != "" {
		if err := c.client.Rollouts.AssignDroplet(ctx, guid, droplet); err != nil {
			return errors.Wrap(err, errUpdateResource)
		}
	}
	return c.saveThenEmit(ctx, cr, func(at *v1alpha1.AppObservation) {
		at.LastRollout = &v1alpha1.AppRolloutObservation{Spec: w.spec, Outcome: app.OutcomeSkipped}
		if w.restart != "" {
			at.LastHandledRestart = w.restart
			at.LastRestart = &v1alpha1.AppRestartObservation{Value: w.restart, Outcome: app.OutcomeSkipped}
		}
	}, event.Normal(reasonRolloutSkipped, "app is stopped, spec applied without a rolling deployment"))
}
