package main

import (
	"strings"
	"testing"

	core "k8s.io/api/core/v1"
)

func TestLogEvidenceDropsClippedCredentialLine(t *testing.T) {
	text := logEvidence([]byte("exporter unavailable password=test-credential\npartial-secret"), true)
	for _, unwanted := range []string{"test-credential", "partial-secret"} {
		if strings.Contains(text, unwanted) {
			t.Fatalf("leaked %q in %q", unwanted, text)
		}
	}
	for _, wanted := range []string{"exporter unavailable", "password=[redacted]", "truncated"} {
		if !strings.Contains(text, wanted) {
			t.Fatalf("missing %q in %q", wanted, text)
		}
	}
}

func TestLogTargetPrioritizesPreviousFailure(t *testing.T) {
	pod := core.Pod{Status: core.PodStatus{ContainerStatuses: []core.ContainerStatus{
		{Name: "sidecar", Ready: true, State: core.ContainerState{Running: &core.ContainerStateRunning{}}},
		{Name: "collector", Ready: true, LastTerminationState: core.ContainerState{Terminated: &core.ContainerStateTerminated{ExitCode: 7}}},
	}}}
	state, previous, ok := logTarget(pod, true)
	if !ok || !previous || state.Name != "collector" {
		t.Fatalf("got %v %v %s", ok, previous, state.Name)
	}
}

func TestTrustedURL(t *testing.T) {
	for _, endpoint := range []string{"http://prom.example", "http://localhost:9090", "https://user:pass@host", "https://host?query=x"} {
		if _, err := trustedURL(endpoint); err == nil {
			t.Fatalf("allowed %s", endpoint)
		}
	}
	for _, endpoint := range []string{"https://prom.example/prometheus", "http://127.0.0.1:9090", "http://[::1]:9090"} {
		if _, err := trustedURL(endpoint); err != nil {
			t.Fatalf("rejected %s: %v", endpoint, err)
		}
	}
}
