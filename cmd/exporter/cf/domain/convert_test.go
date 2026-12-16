package domain

import (
	"context"
	"net/http"
	"testing"

	"github.com/SAP/xp-clifford/yaml"
	"github.com/cloudfoundry/go-cfclient/v3/resource"
	cpresource "github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/SAP/crossplane-provider-cloudfoundry/apis/resources/v1alpha1"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/cftest"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/org"
	"github.com/SAP/crossplane-provider-cloudfoundry/cmd/exporter/cf/resources"
)

const (
	crdFile    = "cloudfoundry.crossplane.io_domains.yaml"
	domainGUID = "11111111-2222-3333-4444-555555555555"
)

type recordingEventHandler struct {
	warnings  []error
	resources []cpresource.Object
}

func (h *recordingEventHandler) Warn(err error) {
	h.warnings = append(h.warnings, err)
}

func (h *recordingEventHandler) Resource(r cpresource.Object) {
	h.resources = append(h.resources, r)
}

func (*recordingEventHandler) Stop() {}

func newDomain(orgGUID string) *res {
	d := &resource.Domain{
		Name:     "apps.example.com",
		Resource: resource.Resource{GUID: domainGUID},
	}
	if orgGUID != "" {
		d.Relationships.Organization = &resource.ToOneRelationship{Data: &resource.Relationship{GUID: orgGUID}}
	}
	return &res{Domain: d, ResourceWithComment: yaml.NewResourceWithComment(nil)}
}

func setupOrgs(t *testing.T) {
	t.Helper()
	viper.Reset()
	org.Reset()
	t.Cleanup(func() {
		viper.Reset()
		org.Reset()
	})
	viper.Set(org.KindName, []string{".*"})
}

func TestConvertDomainSharedDomainHasNoOrg(t *testing.T) {
	evHandler := &recordingEventHandler{}

	got := convertDomain(context.Background(), nil, newDomain(""), evHandler, true)

	managed, ok := got.Resource().(*v1alpha1.Domain)
	require.True(t, ok, "expected *v1alpha1.Domain, got %T", got.Resource())
	require.Equal(t, v1alpha1.OrgReference{}, managed.Spec.ForProvider.OrgReference)
	require.Empty(t, evHandler.warnings)
	cftest.ValidateAgainstCRD(t, managed, v1alpha1.Domain_GroupVersionKind, crdFile)
}

func TestConvertDomainSetsOrgGUID(t *testing.T) {
	evHandler := &recordingEventHandler{}

	got := convertDomain(context.Background(), nil, newDomain("org-1"), evHandler, false)

	managed := got.Resource().(*v1alpha1.Domain)
	require.Equal(t, "org-1", *managed.Spec.ForProvider.Org)
	require.Nil(t, managed.Spec.ForProvider.OrgRef)
	require.Empty(t, evHandler.warnings)
	cftest.ValidateAgainstCRD(t, managed, v1alpha1.Domain_GroupVersionKind, crdFile)
}

func TestConvertDomainSetsSharedOrgs(t *testing.T) {
	d := newDomain("org-1")
	d.Relationships.SharedOrganizations = &resource.ToManyRelationships{
		Data: []resource.Relationship{{GUID: "org-2"}, {GUID: "org-3"}},
	}

	got := convertDomain(context.Background(), nil, d, &recordingEventHandler{}, false)

	managed := got.Resource().(*v1alpha1.Domain)
	require.Len(t, managed.Spec.ForProvider.SharedOrgs, 2)
	require.Equal(t, "org-2", *managed.Spec.ForProvider.SharedOrgs[0])
	require.Equal(t, "org-3", *managed.Spec.ForProvider.SharedOrgs[1])
	cftest.ValidateAgainstCRD(t, managed, v1alpha1.Domain_GroupVersionKind, crdFile)
}

func TestConvertDomainResolvesOrgReference(t *testing.T) {
	setupOrgs(t)
	cfClient, srv := cftest.NewClient(t)
	srv.Handle("/v3/organizations", func(*http.Request) any {
		return []*resource.Organization{{Name: "my-org", Resource: resource.Resource{GUID: "org-1"}}}
	})
	evHandler := &recordingEventHandler{}

	got := convertDomain(context.Background(), cfClient, newDomain("org-1"), evHandler, true)

	managed := got.Resource().(*v1alpha1.Domain)
	require.Empty(t, evHandler.warnings)
	require.Nil(t, managed.Spec.ForProvider.Org)
	require.NotNil(t, managed.Spec.ForProvider.OrgRef)
	wantName, err := org.GetK8sResourceNameByID(context.Background(), cfClient, "org-1")
	require.NoError(t, err)
	require.Equal(t, wantName, managed.Spec.ForProvider.OrgRef.Name)
	cftest.ValidateAgainstCRD(t, managed, v1alpha1.Domain_GroupVersionKind, crdFile)
}

func TestConvertDomainKeepsOrgGUIDWhenReferenceUnresolved(t *testing.T) {
	setupOrgs(t)
	cfClient, srv := cftest.NewClient(t)
	srv.Handle("/v3/organizations", func(*http.Request) any {
		return []*resource.Organization{{Name: "my-org", Resource: resource.Resource{GUID: "org-1"}}}
	})
	evHandler := &recordingEventHandler{}

	got := convertDomain(context.Background(), cfClient, newDomain("other-org"), evHandler, true)

	managed := got.Resource().(*v1alpha1.Domain)
	require.Len(t, evHandler.warnings, 1)
	require.ErrorContains(t, evHandler.warnings[0], "cannot resolve org reference")
	require.Equal(t, "other-org", *managed.Spec.ForProvider.Org)
	require.Nil(t, managed.Spec.ForProvider.OrgRef)
	cftest.ValidateAgainstCRD(t, managed, v1alpha1.Domain_GroupVersionKind, crdFile)
}

func TestConvertDomain(t *testing.T) {
	d := newDomain("")
	d.Internal = true
	d.RouterGroup = &resource.Relationship{GUID: "rg-1"}
	d.Metadata = &resource.Metadata{
		Labels: map[string]*string{
			"team":                                ptr.To("cf"),
			cpresource.ExternalResourceTagKeyName: ptr.To("source-cr"),
		},
		Annotations: map[string]*string{
			"note": ptr.To("keep"),
			cpresource.ExternalResourceTagKeyProvider: ptr.To("provider"),
		},
	}

	got := convertDomain(context.Background(), nil, d, &recordingEventHandler{}, false)

	want := &v1alpha1.Domain{
		TypeMeta: metav1.TypeMeta{
			Kind:       v1alpha1.Domain_Kind,
			APIVersion: v1alpha1.CRDGroupVersion.String(),
		},
		ObjectMeta: metav1.ObjectMeta{
			Name: "apps.example.com",
			Annotations: map[string]string{
				"crossplane.io/external-name": domainGUID,
			},
		},
		Spec: v1alpha1.DomainSpec{
			ClusterManagedResourceSpec: xpv2.ClusterManagedResourceSpec{
				ManagementPolicies: []xpv2.ManagementAction{xpv2.ManagementActionObserve},
			},
			ForProvider: v1alpha1.DomainParameters{
				Name:        "apps.example.com",
				Internal:    ptr.To(true),
				RouterGroup: ptr.To("rg-1"),
				ResourceMetadata: v1alpha1.ResourceMetadata{
					Labels:      map[string]*string{"team": ptr.To("cf")},
					Annotations: map[string]*string{"note": ptr.To("keep")},
				},
			},
		},
	}
	managed := got.Resource().(*v1alpha1.Domain)
	require.Equal(t, want, managed)
	require.Nil(t, managed.Spec.ForProvider.Domain, "deprecated domain field must be omitted")
	require.Nil(t, managed.Spec.ForProvider.SubDomain, "deprecated subDomain field must be omitted")
	cftest.ValidateAgainstCRD(t, managed, v1alpha1.Domain_GroupVersionKind, crdFile)
}

func TestConvertDomainWithoutRouterGroupAndMetadata(t *testing.T) {
	d := newDomain("")
	d.RouterGroup = &resource.Relationship{}

	got := convertDomain(context.Background(), nil, d, &recordingEventHandler{}, false)

	managed := got.Resource().(*v1alpha1.Domain)
	require.Equal(t, ptr.To(false), managed.Spec.ForProvider.Internal)
	require.Nil(t, managed.Spec.ForProvider.RouterGroup)
	require.Equal(t, v1alpha1.ResourceMetadata{}, managed.Spec.ForProvider.ResourceMetadata)
	cftest.ValidateAgainstCRD(t, managed, v1alpha1.Domain_GroupVersionKind, crdFile)
}

func TestConvertDomainKeepsComments(t *testing.T) {
	d := newDomain("")
	d.AddComment("source comment")

	got := convertDomain(context.Background(), nil, d, &recordingEventHandler{}, false)

	comment, commented := got.Comment()
	require.True(t, commented)
	require.Contains(t, comment, "source comment")
}

func TestGenerateK8sResourceName(t *testing.T) {
	tests := []struct {
		name string
		cf   string
		want string
	}{
		{name: "domain name is kept", cf: "apps.example.com", want: "apps.example.com"},
		{name: "name is sanitized", cf: "Apps_Dev.Example.com", want: "apps-dev.example.com"},
		{name: "empty name", cf: "", want: resources.UndefinedName},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := newDomain("")
			d.Name = tt.cf

			require.Equal(t, tt.want, d.GenerateK8sResourceName())
		})
	}
}
