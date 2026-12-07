package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	apps "k8s.io/api/apps/v1"
	core "k8s.io/api/core/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

const appsAPI = "/apis/apps/v1"
const coreAPI = "/api/v1"
const revisionAnnotation = "deployment.kubernetes.io/revision"

func (c cluster) rollout(ctx context.Context, name string, collector bool) (string, error) {
	var deployment apps.Deployment
	if err := c.json(ctx, c.namespaced(appsAPI, "deployments/"+name), nil, &deployment); err != nil {
		return "", fmt.Errorf("cannot read Deployment %s in %s (%v)", name, c.scope(), err)
	}
	var out strings.Builder
	fmt.Fprintf(&out, "%s · Deployment %s\n", c.scope(), name)
	status := deployment.Status
	replicas := int32(1)
	if deployment.Spec.Replicas != nil {
		replicas = *deployment.Spec.Replicas
	}
	fmt.Fprintf(&out, "Generation %d, observed %d · desired=%d updated=%d ready=%d available=%d\n",
		deployment.Generation, status.ObservedGeneration, replicas, status.UpdatedReplicas, status.ReadyReplicas, status.AvailableReplicas)
	for _, condition := range status.Conditions[:min(3, len(status.Conditions))] {
		fmt.Fprintf(&out, "%s=%s %s — %s\n", safeText(string(condition.Type), 40), safeText(string(condition.Status), 20),
			safeText(condition.Reason, 80), safeText(condition.Message, 240))
	}
	for _, container := range deployment.Spec.Template.Spec.Containers[:min(4, len(deployment.Spec.Template.Spec.Containers))] {
		fmt.Fprintf(&out, "Desired container %s · image=%s", safeText(container.Name, 64), safeText(container.Image, 180))
		if probe := container.ReadinessProbe; probe != nil {
			switch {
			case probe.HTTPGet != nil:
				fmt.Fprintf(&out, " · HTTP readiness port=%s", safeText(probe.HTTPGet.Port.String(), 64))
			case probe.TCPSocket != nil:
				fmt.Fprintf(&out, " · TCP readiness port=%s", safeText(probe.TCPSocket.Port.String(), 64))
			case probe.GRPC != nil:
				fmt.Fprintf(&out, " · gRPC readiness port=%d", probe.GRPC.Port)
			case probe.Exec != nil:
				out.WriteString(" · exec readiness probe")
			}
		}
		out.WriteByte('\n')
	}
	selector, err := meta.LabelSelectorAsSelector(deployment.Spec.Selector)
	if err != nil || selector.Empty() || deployment.UID == "" {
		partial(&out, "Deployment membership", errors.New("selector or UID is unavailable"))
		return strings.TrimSpace(out.String()), nil
	}
	var sets apps.ReplicaSetList
	var pods core.PodList
	var setErr, podErr error
	query := url.Values{"labelSelector": {selector.String()}, "limit": {"100"}}
	var reads sync.WaitGroup
	reads.Go(func() { setErr = c.json(ctx, c.namespaced(appsAPI, "replicasets"), query, &sets) })
	reads.Go(func() { podErr = c.json(ctx, c.namespaced(coreAPI, "pods"), query, &pods) })
	deploymentEvents := ""
	reads.Go(func() { deploymentEvents = c.events(ctx, deployment.UID) })
	reads.Wait()
	out.WriteString(deploymentEvents)

	if setErr != nil {
		partial(&out, "ReplicaSets", setErr)
	}
	if podErr != nil {
		partial(&out, "Pods", podErr)
	}
	if setErr != nil || podErr != nil {
		return strings.TrimSpace(out.String()), nil
	}
	if sets.Continue != "" || pods.Continue != "" {
		out.WriteString("Membership listing reached the API page limit; Pod evidence is partial.\n")
	}
	ownedSets := map[types.UID]*apps.ReplicaSet{}
	for i := range sets.Items {
		set := &sets.Items[i]
		owner := meta.GetControllerOf(set)
		if owner != nil && owner.Kind == "Deployment" && owner.UID == deployment.UID && set.UID != "" {
			ownedSets[set.UID] = set
		}
	}
	var owned []core.Pod
	for i := range pods.Items {
		pod := &pods.Items[i]
		owner := meta.GetControllerOf(pod)
		if owner != nil && owner.Kind == "ReplicaSet" && ownedSets[owner.UID] != nil && validName(pod.Name) {
			owned = append(owned, *pod)
		}
	}
	revision := deployment.Annotations[revisionAnnotation]
	score := func(pod core.Pod) int {
		value := podPriority(pod)
		if revision != "" && value > 0 && ownedSets[meta.GetControllerOf(&pod).UID].Annotations[revisionAnnotation] == revision {
			value += 4
		}
		return value
	}
	slices.SortFunc(owned, func(a, b core.Pod) int {
		if result := cmp.Compare(score(b), score(a)); result != 0 {
			return result
		}
		return b.CreationTimestamp.Time.Compare(a.CreationTimestamp.Time)
	})
	fmt.Fprintf(&out, "Owned Pods observed: %d across %d ReplicaSet(s)\n", len(owned), len(ownedSets))
	if len(owned) > 5 {
		out.WriteString("Showing details for up to five Pods, prioritizing the current revision and unhealthy Pods.\n")
	}
	for _, pod := range owned[:min(5, len(owned))] {
		owner := meta.GetControllerOf(&pod)
		set := ownedSets[owner.UID]
		fmt.Fprintf(&out, "Pod %s (%s, revision %s) · %s%s\n", safeText(pod.Name, 128), safeText(set.Name, 128),
			safeText(set.Annotations[revisionAnnotation], 40),
			safeText(string(pod.Status.Phase), 32), podConditions(pod))
		all := statuses(pod)
		for _, state := range all[:min(4, len(all))] {
			fmt.Fprintf(&out, "  %s ready=%t restarts=%d%s\n", safeText(state.Name, 64), state.Ready, state.RestartCount, containerReason(state))
		}
	}

	evidence := make([]string, min(2, len(owned)))
	for i := range evidence {
		reads.Go(func() {
			pod := owned[i]
			var details strings.Builder
			fmt.Fprintf(&details, "Evidence for %s\n", safeText(pod.Name, 128))
			details.WriteString(c.events(ctx, pod.UID))
			if state, previous, ok := logTarget(pod, collector); ok {
				details.WriteString(c.logs(ctx, pod.Name, state.Name, previous))
			}
			evidence[i] = details.String()
		})
	}
	var metrics string
	if collector {
		reads.Go(func() { metrics = c.collectorMetrics(ctx, owned) })
	}
	reads.Wait()
	for _, item := range evidence {
		out.WriteString(item)
	}
	out.WriteString(metrics)
	return strings.TrimSpace(out.String()), nil
}

func statuses(pod core.Pod) []core.ContainerStatus {
	return slices.Concat(pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses)
}

func podPriority(pod core.Pod) int {
	if pod.DeletionTimestamp != nil {
		return 0
	}
	for _, status := range statuses(pod) {
		if !status.Ready && status.RestartCount > 0 {
			return 3
		}
	}
	for _, condition := range pod.Status.Conditions {
		if condition.Type == core.PodReady && condition.Status == core.ConditionTrue {
			return 1
		}
	}
	return 2
}

func podConditions(pod core.Pod) string {
	for _, condition := range pod.Status.Conditions {
		if condition.Type == core.PodReady || (condition.Type == core.PodScheduled && condition.Status == core.ConditionFalse) {
			return fmt.Sprintf(" · %s=%s %s %s", safeText(string(condition.Type), 24), safeText(string(condition.Status), 16),
				safeText(condition.Reason, 60), safeText(condition.Message, 150))
		}
	}
	return ""
}

func containerReason(status core.ContainerStatus) string {
	var out strings.Builder
	if waiting := status.State.Waiting; waiting != nil {
		fmt.Fprintf(&out, " · waiting=%s %s", safeText(waiting.Reason, 60), safeText(waiting.Message, 150))
	}
	if exited := status.State.Terminated; exited != nil {
		fmt.Fprintf(&out, " · terminated=%s exit=%d", safeText(exited.Reason, 60), exited.ExitCode)
		if message := safeText(exited.Message, 150); message != "" {
			fmt.Fprintf(&out, " — %s", message)
		}
	}
	if exited := status.LastTerminationState.Terminated; exited != nil {
		fmt.Fprintf(&out, " · last termination=%s exit=%d", safeText(exited.Reason, 60), exited.ExitCode)
		if message := safeText(exited.Message, 150); message != "" {
			fmt.Fprintf(&out, " — %s", message)
		}
	}
	return out.String()
}

func logTarget(pod core.Pod, collector bool) (core.ContainerStatus, bool, bool) {
	all := statuses(pod)
	for _, state := range all {
		if state.LastTerminationState.Terminated != nil && validName(state.Name) {
			return state, true, true
		}
	}
	for _, state := range all {
		if (state.State.Running != nil || state.State.Terminated != nil) && (collector || !state.Ready) && validName(state.Name) {
			return state, false, true
		}
	}
	return core.ContainerStatus{}, false, false
}

func (c cluster) logs(ctx context.Context, pod, container string, previous bool) string {
	data, clipped, err := c.readLogs(ctx, pod, container, previous)
	note := ""
	if previous && err != nil && ctx.Err() == nil {
		note = fmt.Sprintf("  Logs %s previous=true unavailable (%v); trying current container logs.\n", container, err)
		previous = false
		data, clipped, err = c.readLogs(ctx, pod, container, previous)
	}
	if err != nil {
		return note + fmt.Sprintf("  Logs %s previous=%t unavailable (%v)\n", container, previous, err)
	}
	return note + fmt.Sprintf("  Logs %s previous=%t (untrusted):\n%s\n", container, previous, logEvidence(data, clipped))
}

func (c cluster) readLogs(ctx context.Context, pod, container string, previous bool) ([]byte, bool, error) {
	data, clipped, err := get(ctx, c.client, c.url, c.namespaced(coreAPI, "pods/"+pod+"/log"), url.Values{
		"container": {container}, "previous": {fmt.Sprint(previous)}, "tailLines": {"25"}, "timestamps": {"true"},
	}, 32<<10)
	if err == nil && strings.HasPrefix(string(data), "unable to retrieve container logs for ") {
		err = errors.New("container runtime could not retrieve logs")
	}
	return data, clipped, err
}

func (c cluster) events(ctx context.Context, uid types.UID) string {
	if uid == "" {
		return ""
	}
	var list core.EventList
	err := c.json(ctx, c.namespaced(coreAPI, "events"), url.Values{"fieldSelector": {"involvedObject.uid=" + string(uid)}, "limit": {"40"}}, &list)
	if err != nil {
		return fmt.Sprintf("  Events unavailable (%v)\n", err)
	}
	events := slices.DeleteFunc(list.Items, func(event core.Event) bool { return event.InvolvedObject.UID != uid })
	slices.SortFunc(events, func(a, b core.Event) int {
		aWarning, bWarning := a.Type == core.EventTypeWarning, b.Type == core.EventTypeWarning
		if aWarning != bWarning {
			if aWarning {
				return -1
			}
			return 1
		}
		return lastEvent(b).Compare(lastEvent(a))
	})
	var out strings.Builder
	for _, event := range events[:min(3, len(events))] {
		timestamp := lastEvent(event)
		when := ""
		if !timestamp.IsZero() {
			when = timestamp.UTC().Format(time.RFC3339) + " "
		}
		fmt.Fprintf(&out, "  Event %s%s %s — %s\n", when, safeText(event.Type, 24), safeText(event.Reason, 60), safeText(event.Message, 220))
	}
	if list.Continue != "" {
		out.WriteString("  Event listing reached the API page limit.\n")
	}
	return out.String()
}

func lastEvent(event core.Event) time.Time {
	if event.Series != nil && !event.Series.LastObservedTime.IsZero() {
		return event.Series.LastObservedTime.Time
	}
	if !event.LastTimestamp.IsZero() {
		return event.LastTimestamp.Time
	}
	if !event.EventTime.IsZero() {
		return event.EventTime.Time
	}
	return event.CreationTimestamp.Time
}
