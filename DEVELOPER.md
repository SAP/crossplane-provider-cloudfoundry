# Development Setup

See the [contribution guide](CONTRIBUTING.md) for pull requests, reviews and E2E approval.

## Local Setup

Ensure you have the following tools installed:
- git
- go
- golangci-lint
- make
- docker
- helm
- kind
- kubectl
- k9s

## Developing

Fork the repository on GitHub. Replace `YOUR-GITHUB-LOGIN` with the owner of your fork and `my-change` with your branch name.

```console
git clone https://github.com/YOUR-GITHUB-LOGIN/crossplane-provider-cloudfoundry.git
cd crossplane-provider-cloudfoundry
git remote add upstream https://github.com/SAP/crossplane-provider-cloudfoundry.git
git fetch upstream
git switch -c my-change upstream/main
```

Push your commits to your fork with `git push -u origin my-change`. For a backport, start your branch from the corresponding upstream maintenance branch.

init and update submodules:

```console
make submodules
```

Configure connection details to your local development environment in `examples/providerconfig/` directory. You can use the `examples/providerconfig/providerconfig.yaml` and `examples/providerconfig/secret.yaml.tmpl` as a template.


You can now start developing the provider.

## Local Build

Run code-generation pipeline:

```console
make generate
```

To test the provider with a local kind cluster, first run:

```console
make dev-debug
```

This create a dev cluster, install crossplane, and install the provider. You can use `k9s` to check the status of the cluster. You can also use `kubectl` to apply and test custom resources.

Then, in another terminal, run

```console
make run
```

This runs the controller locally.

## Local Kind Build

If you want to run the controller component and the CrossPlane controller in the same local kind cluster, run:

```console
make local-deploy
```

## Local e2e test

Build the provider locally.

```console
make build
```

Run the local E2E test with credentials for your own Cloud Foundry test environment.

```console
export CF_ENVIRONMENT=https://cf-environment.com
export CF_CREDENTIALS='{"username":"YOUR-TEST-USER","email":"YOUR-TEST-EMAIL","password":"YOUR-TEST-PASSWORD"}'
make test-acceptance
```

## Publishing a release

A provider developer can dispatch **Publish Release Candidate** or **Release** from Actions on `main` or a protected maintenance branch listed in the `release` environment, including `release-1.4`. For a final release, enter the version in `nextVersion`, for example `v1.4.1`. Its E2E run uses `pr-e2e-no-approval` on the selected branch.

Both workflows wait for a designated release reviewer other than the requester to approve the `release` environment. The publisher then pushes the package. A final release also creates the version tag and GitHub Release. Release reviewers are provider developers and repository admins listed on the environment.

## Report a Bug

For filing bugs, suggesting improvements, or requesting new features, please
open an [issue](https://github.com/SAP/crossplane-provider-cloudfoundry/issues).

<a href="mailto:Daniel.Lou@example.com">![owner](/Rep_Lou.png)</a>
