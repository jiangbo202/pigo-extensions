package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	apps "k8s.io/api/apps/v1"
	core "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/yaml"
)

type previewResource struct {
	API  string          `json:"api"`
	Kind string          `json:"kind"`
	Name string          `json:"name"`
	Body json.RawMessage `json:"body"`
}

func previewManifest(workspace, name, image string) ([]previewResource, string, error) {
	if !filepath.IsLocal(name) || filepath.Clean(name) != name ||
		(!strings.HasSuffix(name, ".yaml") && !strings.HasSuffix(name, ".yml")) {
		return nil, "", errors.New("choose a workspace-relative .yaml or .yml file")
	}
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, "", errors.New("cannot open the preview workspace")
	}
	defer root.Close()
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, "", errors.New("cannot open the manifest inside the workspace")
	}
	defer file.Close()
	info, err := file.Stat()
	const limit = 256 << 10
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, "", errors.New("preview requires a regular manifest file of at most 256 KiB")
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || len(data) > limit {
		return nil, "", errors.New("cannot read the complete preview manifest")
	}
	return parsePreviewManifest(strings.NewReader(string(data)), image)
}

func parsePreviewManifest(input io.Reader, image string) ([]previewResource, string, error) {
	decoder := yaml.NewYAMLOrJSONDecoder(input, 4096)
	var resources []previewResource
	deployment := ""
	for index := 1; ; index++ {
		var data json.RawMessage
		err := decoder.Decode(&data)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil || index > 12 {
			return nil, "", errors.New("preview requires valid YAML with at most 12 documents")
		}
		if len(data) == 0 || string(data) == "null" {
			continue
		}
		var kind meta.TypeMeta
		if json.Unmarshal(data, &kind) != nil {
			return nil, "", fmt.Errorf("invalid manifest document %d", index)
		}
		var resource previewResource
		var body any
		switch {
		case kind.APIVersion == "apps/v1" && kind.Kind == "Deployment" && deployment == "":
			var item apps.Deployment
			if json.Unmarshal(data, &item) != nil || !validName(item.Name) {
				return nil, "", errors.New("preview requires a valid named Deployment")
			}
			if err := preparePreviewDeployment(&item, image); err != nil {
				return nil, "", err
			}
			deployment = item.Name
			resource = previewResource{API: appsAPI, Kind: "deployments", Name: item.Name}
			body = item
		case kind.APIVersion == "v1" && kind.Kind == "Service":
			var item core.Service
			if json.Unmarshal(data, &item) != nil || !validName(item.Name) {
				return nil, "", errors.New("preview requires valid named Services")
			}
			if (item.Spec.Type != "" && item.Spec.Type != core.ServiceTypeClusterIP) ||
				len(item.Spec.ExternalIPs) != 0 || item.Spec.ExternalName != "" || item.Spec.ClusterIP != "" ||
				len(item.Spec.ClusterIPs) != 0 || len(item.Spec.Selector) == 0 {
				return nil, "", errors.New("preview supports selector-based ClusterIP Services with dynamically assigned addresses")
			}
			for _, port := range item.Spec.Ports {
				if port.NodePort != 0 {
					return nil, "", errors.New("preview Services cannot publish NodePorts")
				}
			}
			item.ObjectMeta = previewMetadata(item.ObjectMeta)
			item.Status = core.ServiceStatus{}
			resource = previewResource{API: coreAPI, Kind: "services", Name: item.Name}
			body = item
		default:
			return nil, "", fmt.Errorf("document %d: preview supports one apps/v1 Deployment and optional v1 Services", index)
		}
		resource.Body, err = json.Marshal(body)
		if err != nil {
			return nil, "", errors.New("cannot stage preview resources")
		}
		resources = append(resources, resource)
	}
	if deployment == "" {
		return nil, "", errors.New("the preview manifest needs one Deployment")
	}
	return resources, deployment, nil
}

func previewMetadata(item meta.ObjectMeta) meta.ObjectMeta {
	return meta.ObjectMeta{Name: item.Name, Namespace: previewNamespace, Labels: item.Labels}
}

func preparePreviewDeployment(item *apps.Deployment, image string) error {
	spec := &item.Spec.Template.Spec
	if len(spec.Containers) != 1 || len(spec.InitContainers) != 0 || len(spec.EphemeralContainers) != 0 {
		return errors.New("preview supports one application container and no init or ephemeral containers")
	}
	if spec.HostNetwork || spec.HostIPC || spec.HostPID || spec.NodeName != "" ||
		spec.ServiceAccountName != "" && spec.ServiceAccountName != "default" {
		return errors.New("preview requires pod-local namespaces and the default service account")
	}
	for i := range spec.Volumes {
		volume := &spec.Volumes[i]
		if volume.EmptyDir == nil {
			return errors.New("preview supports only emptyDir volumes")
		}
		// Retain just emptyDir if malformed input supplied more than one source.
		volume.VolumeSource = core.VolumeSource{EmptyDir: volume.EmptyDir}
	}
	if item.Spec.Replicas != nil && (*item.Spec.Replicas < 1 || *item.Spec.Replicas > 3) {
		return errors.New("preview supports one to three replicas")
	}
	if spec.Containers[0].SecurityContext != nil && spec.Containers[0].SecurityContext.Privileged != nil &&
		*spec.Containers[0].SecurityContext.Privileged {
		return errors.New("preview does not run privileged workloads")
	}
	for _, port := range spec.Containers[0].Ports {
		if port.HostPort != 0 {
			return errors.New("preview does not allow host ports")
		}
	}
	item.ObjectMeta = previewMetadata(item.ObjectMeta)
	item.Status = apps.DeploymentStatus{}
	item.Spec.Template.ObjectMeta = meta.ObjectMeta{Labels: item.Spec.Template.Labels}
	spec.AutomountServiceAccountToken = new(bool)
	spec.ImagePullSecrets = nil
	spec.Containers[0].Image = image
	spec.Containers[0].ImagePullPolicy = core.PullNever
	return nil
}
