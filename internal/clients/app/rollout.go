package app

import (
	"context"

	cfv3 "github.com/cloudfoundry/go-cfclient/v3/client"
	"github.com/cloudfoundry/go-cfclient/v3/operation"
	"github.com/cloudfoundry/go-cfclient/v3/resource"
	"github.com/pkg/errors"
	"gopkg.in/yaml.v3"

	"github.com/SAP/crossplane-provider-cloudfoundry/apis/resources/v1alpha1"
)

// RolloutClient runs the CF steps that precede a rolling deployment.
// It mirrors the steps of go-cfclient's push operation, without restarting the app.
type RolloutClient interface {
	// ApplyManifest applies the manifest to the app's space and waits for the job.
	ApplyManifest(ctx context.Context, appGUID string, manifest *operation.AppManifest) error
	// StageDockerImage returns the GUID of a staged droplet of image: the one left by an
	// earlier attempt whose deployment CF rejected, else a newly staged one.
	StageDockerImage(ctx context.Context, appGUID, image string, creds *DockerCredentials) (string, error)
	// AssignDroplet makes the droplet the app's current droplet.
	AssignDroplet(ctx context.Context, appGUID, dropletGUID string) error
}

// rolloutClient implements RolloutClient
type rolloutClient struct {
	client *cfv3.Client
}

// NewRolloutClient creates a new RolloutClient
func NewRolloutClient(client *cfv3.Client) RolloutClient {
	return &rolloutClient{client: client}
}

// ApplyManifest applies the manifest to the app's space and waits for the job.
func (r *rolloutClient) ApplyManifest(ctx context.Context, appGUID string, manifest *operation.AppManifest) error {
	app, err := r.client.Applications.Get(ctx, appGUID)
	if err != nil {
		return errors.Wrap(err, "cannot get app")
	}
	// The API requires an applications array, as in go-cfclient's applySpaceManifest.
	manifestBytes, err := yaml.Marshal(&operation.Manifest{Applications: []*operation.AppManifest{manifest}})
	if err != nil {
		return errors.Wrap(err, "cannot marshal app manifest")
	}
	jobGUID, err := r.client.Manifests.ApplyManifest(ctx, app.Relationships.Space.Data.GUID, string(manifestBytes))
	if err != nil {
		return errors.Wrap(err, "cannot apply app manifest")
	}
	if err := r.client.Jobs.PollComplete(ctx, jobGUID, nil); err != nil {
		return errors.Wrap(err, "error waiting for app manifest to apply")
	}
	return nil
}

// StageDockerImage returns the GUID of a staged droplet of image: the one left by an
// earlier attempt whose deployment CF rejected, else a newly staged one.
func (r *rolloutClient) StageDockerImage(ctx context.Context, appGUID, image string, creds *DockerCredentials) (string, error) {
	reused, err := r.stagedDroplet(ctx, appGUID, image)
	if err != nil || reused != "" {
		return reused, err
	}
	// Never fall back to the process-wide CF_DOCKER_PASSWORD, as in newAppPushOperation.
	username, password := "", ""
	if creds != nil {
		username, password = creds.Username, creds.Password
	}
	pkg, err := r.client.Packages.Create(ctx, resource.NewDockerPackageCreate(appGUID, image, username, password))
	if err != nil {
		return "", errors.Wrap(err, "cannot create docker package")
	}
	newBuild := resource.NewBuildCreate(pkg.GUID)
	newBuild.Lifecycle = &resource.Lifecycle{
		Type: resource.LifecycleDocker.String(),
		Data: &resource.DockerLifecycle{},
	}
	build, err := r.client.Builds.Create(ctx, newBuild)
	if err != nil {
		return "", errors.Wrap(err, "cannot create build")
	}
	if err := r.client.Builds.PollStaged(ctx, build.GUID, nil); err != nil {
		return "", errors.Wrap(err, "error waiting for build to stage")
	}
	opts := cfv3.NewDropletPackageListOptions()
	opts.States.EqualTo(resource.DropletStateStaged.String())
	droplet, err := r.client.Droplets.SingleForPackage(ctx, pkg.GUID, opts)
	if err != nil {
		return "", errors.Wrap(err, "cannot find staged droplet")
	}
	return droplet.GUID, nil
}

// stagedDroplet returns the staged droplet of the app's newest package if that
// package is a docker package of image, or "" if there is none. CF assigns a
// droplet in the same transaction that creates the deployment, so a rejected
// deployment leaves the droplet staged but unused.
func (r *rolloutClient) stagedDroplet(ctx context.Context, appGUID, image string) (string, error) {
	opts := cfv3.NewPackageListOptions()
	opts.OrderBy = "-created_at"
	opts.PerPage = 1
	pkgs, _, err := r.client.Packages.ListForApp(ctx, appGUID, opts)
	if err != nil {
		return "", errors.Wrap(err, "cannot list packages")
	}
	if len(pkgs) == 0 || pkgs[0].Data.Docker == nil || pkgs[0].Data.Docker.Image != image {
		return "", nil
	}
	dropletOpts := cfv3.NewDropletPackageListOptions()
	dropletOpts.States.EqualTo(resource.DropletStateStaged.String())
	droplets, _, err := r.client.Droplets.ListForPackage(ctx, pkgs[0].GUID, dropletOpts)
	if err != nil {
		return "", errors.Wrap(err, "cannot list droplets")
	}
	if len(droplets) == 0 {
		return "", nil
	}
	return droplets[0].GUID, nil
}

// AssignDroplet makes the droplet the app's current droplet.
func (r *rolloutClient) AssignDroplet(ctx context.Context, appGUID, dropletGUID string) error {
	_, err := r.client.Droplets.SetCurrentAssociationForApp(ctx, appGUID, dropletGUID)
	return errors.Wrap(err, "cannot set current droplet")
}

// ApplySpec applies the manifest today's push would apply (newManifestFromSpec).
func (c *Client) ApplySpec(ctx context.Context, appGUID string, spec v1alpha1.AppParameters, creds *DockerCredentials) error {
	manifest, err := newManifestFromSpec(spec, creds)
	if err != nil {
		return err
	}
	return c.Rollouts.ApplyManifest(ctx, appGUID, manifest)
}
