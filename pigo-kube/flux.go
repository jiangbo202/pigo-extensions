package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type fluxReference struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
}

type fluxResource struct {
	meta.ObjectMeta `json:"metadata"`
	Spec            struct {
		Path      string        `json:"path"`
		SourceRef fluxReference `json:"sourceRef"`
		ChartRef  fluxReference `json:"chartRef"`
		Chart     struct {
			Spec struct {
				SourceRef fluxReference `json:"sourceRef"`
			} `json:"spec"`
		} `json:"chart"`
	} `json:"spec"`
	Status struct {
		ObservedGeneration    int64            `json:"observedGeneration"`
		Conditions            []meta.Condition `json:"conditions"`
		LastAppliedRevision   string           `json:"lastAppliedRevision"`
		LastAttemptedRevision string           `json:"lastAttemptedRevision"`
		Artifact              *struct {
			Revision string `json:"revision"`
		} `json:"artifact"`
		History []struct {
			ChartVersion string `json:"chartVersion"`
			Status       string `json:"status"`
			Version      int    `json:"version"`
		} `json:"history"`
	} `json:"status"`
}

func (c cluster) flux(ctx context.Context, kustomization, helmRelease string) (string, error) {
	var out strings.Builder
	fmt.Fprintln(&out, c.scope())
	observed := 0
	for _, item := range []struct {
		api, resource, kind, name string
	}{
		{"/apis/kustomize.toolkit.fluxcd.io/v1", "kustomizations", "Kustomization", kustomization},
		{"/apis/helm.toolkit.fluxcd.io/v2", "helmreleases", "HelmRelease", helmRelease},
	} {
		if item.name == "" {
			continue
		}
		var object fluxResource
		if err := c.json(ctx, c.namespaced(item.api, item.resource+"/"+item.name), nil, &object); err != nil {
			partial(&out, item.kind+" "+item.name, err)
			continue
		}
		observed++
		describeFlux(&out, item.kind, item.name, object)
		source := object.Spec.SourceRef
		if item.kind == "HelmRelease" {
			source = object.Spec.ChartRef
			if source.Name == "" {
				source = object.Spec.Chart.Spec.SourceRef
			}
		}
		c.fluxSource(ctx, &out, source)
	}
	if observed == 0 {
		return "", errors.New(strings.TrimSpace(out.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

func describeFlux(out *strings.Builder, kind, name string, object fluxResource) {
	fmt.Fprintf(out, "%s %s · generation=%d observed=%d\n", kind, safeText(name, 128), object.Generation, object.Status.ObservedGeneration)
	if object.Generation > object.Status.ObservedGeneration {
		out.WriteString("  Current generation has not been fully observed.\n")
	}
	printField := func(label, value string) {
		if value != "" {
			fmt.Fprintf(out, "  %s: %s\n", label, safeText(value, 250))
		}
	}
	printField("Git path reported by Flux", object.Spec.Path)
	printField("Last attempted revision", object.Status.LastAttemptedRevision)
	printField("Last applied revision", object.Status.LastAppliedRevision)
	if object.Status.Artifact != nil {
		printField("Source artifact revision", object.Status.Artifact.Revision)
	}
	if len(object.Status.History) > 0 {
		entry := object.Status.History[0]
		fmt.Fprintf(out, "  Last recorded Helm release: revision=%d chart=%s status=%s\n", entry.Version,
			safeText(entry.ChartVersion, 100), safeText(entry.Status, 80))
	}
	for _, condition := range object.Status.Conditions[:min(6, len(object.Status.Conditions))] {
		fmt.Fprintf(out, "  %s=%s observed=%d %s — %s\n", safeText(condition.Type, 60),
			safeText(string(condition.Status), 20), condition.ObservedGeneration, safeText(condition.Reason, 80),
			safeText(condition.Message, 260))
	}
}

func (c cluster) fluxSource(ctx context.Context, out *strings.Builder, ref fluxReference) {
	if ref.Name == "" {
		return
	}
	if ref.Namespace != "" && ref.Namespace != c.config.Namespace {
		out.WriteString("  Flux source is outside the configured namespace; source evidence omitted.\n")
		return
	}
	resource := map[string]string{
		"GitRepository": "gitrepositories", "OCIRepository": "ocirepositories", "Bucket": "buckets",
		"HelmRepository": "helmrepositories", "HelmChart": "helmcharts",
	}[ref.Kind]
	if resource == "" || !validName(ref.Name) {
		out.WriteString("  Flux source type or name is unsupported.\n")
		return
	}
	var source fluxResource
	path := c.namespaced("/apis/source.toolkit.fluxcd.io/v1", resource+"/"+ref.Name)
	if err := c.json(ctx, path, nil, &source); err != nil {
		partial(out, "Source "+ref.Kind+" "+ref.Name, err)
		return
	}
	describeFlux(out, ref.Kind, ref.Name, source)
}
