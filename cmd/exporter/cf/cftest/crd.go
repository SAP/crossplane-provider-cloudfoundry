package cftest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	apiextensionsinternal "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/validation"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/yaml"
)

// ValidateAgainstCRD validates obj against the OpenAPI schema of its CRD
// in package/crds, like the Kubernetes API server does on create. It
// fails the test for every schema violation, such as a value that is not
// in an enum.
func ValidateAgainstCRD(t *testing.T, obj any, gvk schema.GroupVersionKind, crdFile string) {
	t.Helper()

	validator := schemaValidator(t, gvk, crdFile)

	// Validate the JSON representation, as the API server receives it.
	raw, err := json.Marshal(obj)
	if err != nil {
		t.Fatalf("cannot marshal object: %v", err)
	}
	var unstructured map[string]any
	if err := json.Unmarshal(raw, &unstructured); err != nil {
		t.Fatalf("cannot unmarshal object: %v", err)
	}
	for _, e := range validation.ValidateCustomResource(nil, unstructured, validator) {
		t.Errorf("%s does not pass the schema validation of %s: %v", gvk.Kind, crdFile, e)
	}
}

// schemaValidator returns the validator of the OpenAPI schema of the
// given kind and version in the CRD file.
func schemaValidator(t *testing.T, gvk schema.GroupVersionKind, crdFile string) validation.SchemaValidator {
	t.Helper()

	crd := readCRD(t, crdFile)
	if crd.Spec.Group != gvk.Group || crd.Spec.Names.Kind != gvk.Kind {
		t.Fatalf("CRD %s does not define %s", crdFile, gvk)
	}
	var openAPISchema *apiextensionsv1.JSONSchemaProps
	for _, v := range crd.Spec.Versions {
		if v.Name == gvk.Version && v.Schema != nil {
			openAPISchema = v.Schema.OpenAPIV3Schema
		}
	}
	if openAPISchema == nil {
		t.Fatalf("CRD %s has no schema for %s", crdFile, gvk)
	}

	var props apiextensionsinternal.JSONSchemaProps
	if err := apiextensionsv1.Convert_v1_JSONSchemaProps_To_apiextensions_JSONSchemaProps(openAPISchema, &props, nil); err != nil {
		t.Fatalf("cannot convert CRD schema: %v", err)
	}
	validator, _, err := validation.NewSchemaValidator(&props)
	if err != nil {
		t.Fatalf("cannot create schema validator: %v", err)
	}
	return validator
}

// readCRD reads a CRD from the package/crds directory. crdFile must be a
// plain file name, such as cloudfoundry.crossplane.io_spaceroles.yaml.
func readCRD(t *testing.T, crdFile string) *apiextensionsv1.CustomResourceDefinition {
	t.Helper()

	if crdFile != filepath.Base(crdFile) {
		t.Fatalf("CRD file must be a file name in package/crds: %s", crdFile)
	}
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot determine the location of the CRDs")
	}
	crdDir := filepath.Join(filepath.Dir(thisFile), "..", "..", "..", "..", "package", "crds")
	data, err := os.ReadFile(filepath.Join(crdDir, crdFile)) //nolint:gosec // crdFile is checked to be a plain file name above.
	if err != nil {
		t.Fatalf("cannot read CRD: %v", err)
	}
	crd := &apiextensionsv1.CustomResourceDefinition{}
	if err := yaml.Unmarshal(data, crd); err != nil {
		t.Fatalf("cannot parse CRD %s: %v", crdFile, err)
	}
	return crd
}
