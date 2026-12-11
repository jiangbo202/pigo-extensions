package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	apps "k8s.io/api/apps/v1"
)

const deploymentFixture = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: demo
  namespace: production
spec:
  selector:
    matchLabels:
      app: demo
  template:
    metadata:
      labels:
        app: demo
    spec:
      containers:
      - name: app
        image: registry.example/demo:prod
`

func TestPreviewStagesLocalImageInPrivateNamespace(t *testing.T) {
	resources, name, err := parsePreviewManifest(strings.NewReader(deploymentFixture), "demo:local")
	if err != nil || name != "demo" || len(resources) != 1 {
		t.Fatalf("manifest: %s %v", name, err)
	}
	var item apps.Deployment
	if err := json.Unmarshal(resources[0].Body, &item); err != nil {
		t.Fatal(err)
	}
	spec := item.Spec.Template.Spec
	if item.Namespace != previewNamespace || spec.Containers[0].Image != "demo:local" ||
		spec.Containers[0].ImagePullPolicy != "Never" || spec.AutomountServiceAccountToken == nil || *spec.AutomountServiceAccountToken {
		t.Fatalf("unexpected staged deployment: %+v", item)
	}
}

func TestPreviewRejectsOutsideFilesAndHostAccess(t *testing.T) {
	for _, yaml := range []string{
		strings.Replace(deploymentFixture, "      containers:", "      hostNetwork: true\n      containers:", 1),
		deploymentFixture + "---\napiVersion: v1\nkind: Namespace\nmetadata: {name: other}\n",
		deploymentFixture + "---\napiVersion: v1\nkind: Service\nmetadata: {name: demo}\nspec: {type: NodePort}\n",
	} {
		if _, _, err := parsePreviewManifest(strings.NewReader(yaml), "demo:local"); err == nil {
			t.Fatalf("accepted unsupported manifest: %s", yaml)
		}
	}
	workspace := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.yaml")
	if err := os.WriteFile(outside, []byte(deploymentFixture), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(workspace, "escaped.yaml")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{outside, "../secret.yaml", "escaped.yaml"} {
		if _, _, err := previewManifest(workspace, name, "demo:local"); err == nil {
			t.Fatalf("accepted out-of-workspace manifest %s", name)
		}
	}
}
