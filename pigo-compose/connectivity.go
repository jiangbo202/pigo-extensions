package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

func (e engine) connectivity(ctx context.Context, workspace, project, from, to string) (string, error) {
	items, err := e.containers(ctx, workspace, project, "")
	if err != nil {
		return "", err
	}
	if len(items) == 0 {
		return "No local Compose service containers found for this working directory.", nil
	}
	var output strings.Builder
	fmt.Fprintf(&output, "Compose project %s · %s → %s\n", items[0].Labels[projectLabel], from, to)
	var services [2][]containerDetails
	for index, service := range []string{from, to} {
		total := 0
		for _, item := range items {
			if item.Labels[serviceLabel] != service {
				continue
			}
			total++
			if total > 3 {
				continue
			}
			detail, err := e.inspect(ctx, item.ID)
			if err != nil {
				fmt.Fprintf(&output, "%s %s: inspection unavailable\n", service, item.ID[:12])
				continue
			}
			services[index] = append(services[index], detail)
			fmt.Fprintf(&output, "%s %s: %s · network mode=%s", service, item.ID[:12],
				safeText(detail.State.Status, 32), safeText(detail.HostConfig.NetworkMode, 80))
			if detail.State.Health != nil {
				fmt.Fprintf(&output, " · health=%s", safeText(detail.State.Health.Status, 32))
			}
			if index == 1 {
				output.WriteString(portEvidence(detail))
			}
			output.WriteByte('\n')
		}
		if total == 0 {
			fmt.Fprintf(&output, "%s: no matching container\n", service)
		}
		if total > 3 {
			fmt.Fprintf(&output, "%s: showing 3 of %d most recent containers\n", service, total)
		}
	}
	runningPairs, sharedPairs, aliasPairs := 0, 0, 0
	networks := map[string]bool{}
	for _, source := range services[0] {
		for _, target := range services[1] {
			if source.State.Status != "running" || target.State.Status != "running" {
				continue
			}
			runningPairs++
			shared, alias := false, false
			for sourceName, sourceNetwork := range source.NetworkSettings.Networks {
				for _, targetNetwork := range target.NetworkSettings.Networks {
					if sourceNetwork.NetworkID == "" || sourceNetwork.NetworkID != targetNetwork.NetworkID {
						continue
					}
					shared = true
					networks[safeText(sourceName, 80)] = true
					alias = alias || slices.Contains(targetNetwork.Aliases, to)
				}
			}
			if shared {
				sharedPairs++
			}
			if alias {
				aliasPairs++
			}
		}
	}
	switch {
	case runningPairs == 0:
		output.WriteString("No inspected source/target pair is running.\n")
	case sharedPairs == 0:
		output.WriteString("No Docker network is shared by the inspected running pairs. Check network attachments and special network modes.\n")
	default:
		names := make([]string, 0, len(networks))
		for name := range networks {
			names = append(names, name)
		}
		slices.Sort(names)
		fmt.Fprintf(&output, "Shared Docker networks (%d/%d running pairs): %s. Target service alias present on %d/%d pairs.\n",
			sharedPairs, runningPairs, strings.Join(names[:min(8, len(names))], ", "), aliasPairs, runningPairs)
	}
	output.WriteString("Topology only. Published ports are for host access. Containers on a shared Compose network normally use the service alias and container port. No DNS or connection probe was performed.")
	return output.String(), nil
}

func portEvidence(detail containerDetails) string {
	ports := map[string]bool{}
	for port := range detail.Config.ExposedPorts {
		ports[safeText(port, 36)] = true
	}
	for port, bindings := range detail.NetworkSettings.Ports {
		port = safeText(port, 36)
		ports[port] = true
		for _, binding := range bindings {
			if binding.HostPort != "" {
				ports[port+" → host:"+safeText(binding.HostPort, 12)] = true
			}
		}
	}
	if len(ports) == 0 {
		return ""
	}
	names := make([]string, 0, len(ports))
	for port := range ports {
		names = append(names, port)
	}
	slices.Sort(names)
	return " · declared/published ports=" + strings.Join(names[:min(8, len(names))], ", ")
}
