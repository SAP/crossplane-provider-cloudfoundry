package app

import (
	"context"
	"fmt"

	cfresource "github.com/cloudfoundry/go-cfclient/v3/resource"
	"github.com/crossplane/crossplane-runtime/v2/pkg/event"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"github.com/pkg/errors"

	"github.com/SAP/crossplane-provider-cloudfoundry/apis/resources/v1alpha1"
	"github.com/SAP/crossplane-provider-cloudfoundry/internal/clients"
	"github.com/SAP/crossplane-provider-cloudfoundry/internal/clients/app"
)

const (
	reasonDeploymentStarted   event.Reason = "DeploymentStarted"
	reasonDeploymentSucceeded event.Reason = "DeploymentSucceeded"
	reasonDeploymentFailed    event.Reason = "DeploymentFailed"
	reasonRestartSkipped      event.Reason = "RestartSkipped"
	reasonRestartDeferred     event.Reason = "RestartDeferred"
	reasonRolloutDeferred     event.Reason = "RolloutDeferred"
)

var (
	errObserveDeployment = "Cannot observe Cloud Foundry deployment of " + resourceKind
	errListDeployments   = "Cannot list Cloud Foundry deployments of " + resourceKind
	errCreateDeployment  = "Cannot create rolling Cloud Foundry deployment of " + resourceKind
	errPersistStatus     = "Cannot persist deployment status of " + resourceKind
)

// work is what the next deployment carries; empty fields mean none.
type work struct{ spec, restart string }

// emit records an event; tests may build an external without a recorder.
func (c *external) emit(cr *v1alpha1.App, e event.Event) {
	if c.recorder == nil {
		return
	}
	c.recorder.Event(cr, e)
}

// deploymentUpToDate holds back spec changes while a deployment runs and
// reports a pending restart as out of date.
func (c *external) deploymentUpToDate(ctx context.Context, cr *v1alpha1.App, specUpToDate bool) (bool, error) {
	if err := c.observeDeployment(ctx, cr); err != nil {
		return false, err
	}
	if app.DeploymentActive(cr.Status.AtProvider.Deployment) {
		return true, nil
	}
	if _, pending := app.PendingRestart(cr); pending {
		return false, nil
	}
	return specUpToDate, nil
}

// observeDeployment refreshes the tracked deployment while it is active and
// records a deleted one as NOT_FOUND.
func (c *external) observeDeployment(ctx context.Context, cr *v1alpha1.App) error {
	prev := cr.Status.AtProvider.Deployment
	if !app.DeploymentActive(prev) {
		return nil
	}

	d, err := c.client.Deployments.Get(ctx, prev.GUID)
	var next *v1alpha1.AppDeploymentObservation
	switch {
	case clients.ErrorIsNotFound(err):
		next = prev.DeepCopy()
		next.State, next.Reason = app.DeploymentStateFinalized, app.DeploymentReasonNotFound
	case err != nil:
		return errors.Wrap(err, errObserveDeployment)
	default:
		next = app.NewDeploymentObservation(d, prev.Spec, prev.Restart)
	}
	if app.DeploymentActive(next) {
		cr.Status.AtProvider.Deployment = next
		return nil
	}
	return c.saveThenEmit(ctx, cr, func(at *v1alpha1.AppObservation) { recordFinal(at, next) }, finalEvent(next))
}

// finalEvent reports the outcome of a final deployment.
func finalEvent(d *v1alpha1.AppDeploymentObservation) event.Event {
	name := fmt.Sprintf("%s deployment %s", d.Strategy, d.GUID)
	if d.Restart == "" && d.Spec == "" {
		name += " (not started by the provider)"
	}
	if d.Reason == app.DeploymentReasonDeployed {
		return event.Normal(reasonDeploymentSucceeded, name+" finished")
	}
	return event.Warning(reasonDeploymentFailed, fmt.Errorf("%s ended with reason %s", name, d.Reason))
}

// saveThenEmit applies set, saves status, then emits e. A failed save restores
// AtProvider so the runtime's write-back after the error cannot drop the event.
func (c *external) saveThenEmit(ctx context.Context, cr *v1alpha1.App, set func(*v1alpha1.AppObservation), e event.Event) error {
	prev := cr.Status.AtProvider.DeepCopy()
	set(&cr.Status.AtProvider)
	if err := c.persistStatus(ctx, cr); err != nil {
		cr.Status.AtProvider = *prev
		return err
	}
	c.emit(cr, e)
	return nil
}

// recordStarted tracks d as the deployment carrying w.
func recordStarted(at *v1alpha1.AppObservation, d *v1alpha1.AppDeploymentObservation, w work) {
	at.Deployment = d
	if w.spec != "" {
		at.LastRollout = &v1alpha1.AppRolloutObservation{Spec: w.spec, Deployment: d.GUID, Outcome: app.OutcomeDeploying}
	}
	if w.restart != "" {
		at.LastHandledRestart = w.restart
		at.LastRestart = &v1alpha1.AppRestartObservation{Value: w.restart, Deployment: d.GUID, Outcome: app.OutcomeDeploying}
	}
}

// recordFinal stores the final deployment d and sets the outcome of the
// rollout and restart that d carried.
func recordFinal(at *v1alpha1.AppObservation, d *v1alpha1.AppDeploymentObservation) {
	at.Deployment = d
	if r := at.LastRollout; r != nil && r.Deployment == d.GUID {
		r.Outcome = app.RolloutOutcome(d.Reason)
	}
	if r := at.LastRestart; r != nil && r.Deployment == d.GUID {
		r.Outcome = app.RestartOutcome(d.Reason)
	}
}

// recoverDeployment adopts the app's latest deployment if it carries w but
// isn't tracked (status save lost after Create), and waits for any other
// active deployment. handled=true means Update must return.
func (c *external) recoverDeployment(ctx context.Context, cr *v1alpha1.App, w work) (bool, error) {
	d, err := c.client.LatestDeployment(ctx, meta.GetExternalName(cr))
	if err != nil {
		return false, errors.Wrap(err, errListDeployments)
	}
	if d == nil {
		return false, nil
	}
	if carriesWork(&cr.Status.AtProvider, d, w) {
		return true, c.adoptDeployment(ctx, cr, d, w)
	}
	if d.Status.Value != app.DeploymentStateActive {
		return false, nil
	}
	e := event.Normal(reasonRestartDeferred, fmt.Sprintf("restart waits for active deployment %s", d.GUID))
	if w.spec != "" {
		e = event.Normal(reasonRolloutDeferred, fmt.Sprintf("rollout waits for active deployment %s", d.GUID))
	}
	return true, c.saveThenEmit(ctx, cr, func(at *v1alpha1.AppObservation) {
		at.Deployment = app.NewDeploymentObservation(d, "", "")
	}, e)
}

// carriesWork reports whether d is an untracked deployment stamped with every
// part of w. The spec stamp only counts while that rollout is still pending.
func carriesWork(at *v1alpha1.AppObservation, d *cfresource.Deployment, w work) bool {
	if w == (work{}) || (at.Deployment != nil && at.Deployment.GUID == d.GUID) {
		return false
	}
	if w.restart != "" && !app.IsRestartDeployment(d, w.restart) {
		return false
	}
	return w.spec == "" || (app.IsSpecDeployment(d, w.spec) && rolloutPending(at.LastRollout, w.spec))
}

// rolloutPending reports whether the rollout of spec was recorded but no deployment started for it.
func rolloutPending(r *v1alpha1.AppRolloutObservation, spec string) bool {
	return r != nil && *r == v1alpha1.AppRolloutObservation{Spec: spec, Outcome: app.OutcomePending}
}

// adoptDeployment tracks d as the deployment carrying w; a final one also
// records its outcome and sends its event.
func (c *external) adoptDeployment(ctx context.Context, cr *v1alpha1.App, d *cfresource.Deployment, w work) error {
	adopted := app.NewDeploymentObservation(d, w.spec, w.restart)
	if !app.DeploymentActive(adopted) {
		return c.saveThenEmit(ctx, cr, func(at *v1alpha1.AppObservation) {
			recordStarted(at, adopted, w)
			recordFinal(at, adopted)
		}, finalEvent(adopted))
	}
	// Kept on a failed save: no event depends on it.
	recordStarted(&cr.Status.AtProvider, adopted, w)
	return c.persistStatus(ctx, cr)
}

// startRestart starts a rolling deployment of the current droplet. A stopped
// app is skipped, because CF would start every instance.
func (c *external) startRestart(ctx context.Context, cr *v1alpha1.App, restart string) error {
	if cr.Status.AtProvider.State == "STOPPED" {
		return c.saveThenEmit(ctx, cr, func(at *v1alpha1.AppObservation) {
			at.LastHandledRestart = restart
			at.LastRestart = &v1alpha1.AppRestartObservation{Value: restart, Outcome: app.OutcomeSkipped}
		}, event.Normal(reasonRestartSkipped, "app is stopped, rolling restart skipped"))
	}
	return c.startDeployment(ctx, cr, meta.GetExternalName(cr), work{restart: restart}, "")
}

// startDeployment creates a rolling deployment carrying w, with droplet if
// set, else the app's current droplet.
func (c *external) startDeployment(ctx context.Context, cr *v1alpha1.App, guid string, w work, droplet string) error {
	d, err := c.client.StartRollingDeployment(ctx, guid, droplet, w.spec, w.restart)
	if err != nil {
		return errors.Wrap(err, errCreateDeployment)
	}
	// Kept even if the save fails: undoing it could start a second deployment,
	// and recoverDeployment adopts it without a second event.
	c.emit(cr, event.Normal(reasonDeploymentStarted, fmt.Sprintf("rolling deployment %s started", d.GUID)))
	recordStarted(&cr.Status.AtProvider, app.NewDeploymentObservation(d, w.spec, w.restart), w)
	// Saved with the deployment, so status never shows a spec rollout as
	// Ready=True. A restart alone leaves Ready to follow the app.
	if w.spec != "" {
		setDeploying(cr, cr.GetCondition(xpv2.TypeReady), d.GUID)
	}
	return c.persistStatus(ctx, cr)
}

// persistStatus saves status right away, so a failed reconciler write after
// Update cannot lose the deployment record.
func (c *external) persistStatus(ctx context.Context, cr *v1alpha1.App) error {
	return errors.Wrap(c.kube.Status().Update(ctx, cr), errPersistStatus)
}
