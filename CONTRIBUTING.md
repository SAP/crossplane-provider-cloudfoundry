# Contributing to an SAP Open Source Project

## General Remarks

You are welcome to contribute content (code, documentation etc.) to this open source project.

There are some important things to know:

1. You must **comply to the license of this project**, **accept the Developer Certificate of Origin** (see below) before being able to contribute. The acknowledgement to the DCO will usually be requested from you as part of your first pull request to this project.
2. Please **adhere to our [Code of Conduct](https://github.com/SAP/.github/blob/main/CODE_OF_CONDUCT.md)**.
3. If you plan to use **generative AI for your contribution**, please see our guideline below.
4. **Not all proposed contributions can be accepted**. Some features may fit another project better or doesn't fit the general direction of this project. Of course, this doesn't apply to most bug fixes, but a major feature implementation for instance needs to be discussed with one of the maintainers first. Possibly, one who touched the related code or module recently. The more effort you invest, the better you should clarify in advance whether the contribution will match the project's direction. The best way would be to just open an issue to discuss the feature you plan to implement (make it clear that you intend to contribute). We will then forward the proposal to the respective code owner. This avoids disappointment.

## Developer Certificate of Origin (DCO)

Contributors will be asked to accept a DCO before they submit the first pull request to this projects, this happens in an automated fashion during the submission process. SAP uses [the standard DCO text of the Linux Foundation](https://developercertificate.org/).

## Contributing with AI-generated code

As artificial intelligence evolves, AI-generated code is becoming valuable for many software projects, including open-source initiatives. While we recognize the potential benefits of incorporating AI-generated content into our open-source projects there a certain requirements that need to be reflected and adhered to when making contributions.

Please see our [guideline for AI-generated code contributions to SAP Open Source Software Projects](https://github.com/SAP/.github/blob/main/CONTRIBUTING_USING_GENAI.md) for these requirements.

## How to Contribute

1. Make sure the change is welcome (see [General Remarks](#general-remarks)).
2. Fork the repository and create a branch in your fork. Everyone uses a fork, including provider developers and repository admins.
3. Commit your change and push the branch to your fork.
4. Open a pull request from that branch to `main` in `SAP/crossplane-provider-cloudfoundry`, or to the relevant maintenance branch for a backport.
5. Follow the link posted by the CLA assistant to your pull request and accept it, as described above.
6. Wait for our code review and approval, possibly enhancing your change on request.
    - Note that the maintainers have many duties. So, depending on the required effort for reviewing, testing, and clarification, this may take a while.
7. Once the change has been approved and merged, we will inform you in a comment.
8. Celebrate!

## Roles

- Contributors open pull requests from their forks. Anyone can contribute.
- Provider developers maintain the provider. They approve E2E runs, review and merge pull requests, and publish releases.
- Repository admins are provider developers who also own the CI and build files listed in [CODEOWNERS](.github/CODEOWNERS) and create maintenance branches.

## Pull request checks and reviews

The installed Renovate app can open dependency updates from its `renovate/*` branches in this repository against `main`. Those PRs go through the same reviews and checks.

For changes beyond Markdown (`.md` and `.mdx`), the E2E tests need Cloud Foundry credentials. A provider developer reviews the exact head commit shown in Actions, then approves `pr-e2e-approval`. Provider developers may approve E2E for their own pull requests. Pushing a new commit requires fresh approval. Confirmed Markdown-only changes skip E2E and still go through the other required checks.

Merge approval is separate. The latest push needs an independent review, and new commits dismiss earlier approvals. Changes to files listed in [CODEOWNERS](.github/CODEOWNERS) also need review from a repository admin. A provider developer can merge once the branch is up to date with its target, the required reviews and checks pass, and review conversations are resolved.
