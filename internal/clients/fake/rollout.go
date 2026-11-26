package fake

import (
	"context"

	"github.com/cloudfoundry/go-cfclient/v3/operation"
	"github.com/cloudfoundry/go-cfclient/v3/resource"
	"github.com/stretchr/testify/mock"
)

// MockRollout mocks the app RolloutClient interface.
type MockRollout struct {
	mock.Mock
}

// ApplyManifest mocks RolloutClient.ApplyManifest
func (m *MockRollout) ApplyManifest(ctx context.Context, appGUID string, manifest *operation.AppManifest) error {
	args := m.Called(appGUID, manifest)
	return args.Error(0)
}

// StageDockerImage mocks RolloutClient.StageDockerImage
func (m *MockRollout) StageDockerImage(ctx context.Context, appGUID, image string, creds *resource.DockerCredentials) (string, error) {
	args := m.Called(appGUID, image)
	return args.String(0), args.Error(1)
}

// AssignDroplet mocks RolloutClient.AssignDroplet
func (m *MockRollout) AssignDroplet(ctx context.Context, appGUID, dropletGUID string) error {
	args := m.Called(appGUID, dropletGUID)
	return args.Error(0)
}
