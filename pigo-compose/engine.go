package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	workingDirLabel = "com.docker.compose.project.working_dir"
	projectLabel    = "com.docker.compose.project"
	serviceLabel    = "com.docker.compose.service"
	maxEngineJSON   = 2 << 20
	maxLogResponse  = 96 << 10
)

var containerID = regexp.MustCompile(`^[0-9a-f]{64}$`)

type engine struct{ client *http.Client }

func localEngine() engine {
	return engine{client: &http.Client{
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", "/var/run/docker.sock")
		}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (e engine) get(ctx context.Context, path string, query url.Values) (io.ReadCloser, error) {
	endpoint := url.URL{Scheme: "http", Host: "docker", Path: path, RawQuery: query.Encode()}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, err
	}
	response, err := e.client.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return nil, errors.New("Docker inspection timed out")
		}
		return nil, errors.New("cannot reach the local Docker Engine at /var/run/docker.sock; check that Docker is running and the socket is accessible")
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		return nil, fmt.Errorf("Docker Engine rejected the inspection (HTTP %d)", response.StatusCode)
	}
	return response.Body, nil
}

func (e engine) getJSON(ctx context.Context, path string, query url.Values, target any) error {
	body, err := e.get(ctx, path, query)
	if err != nil {
		return err
	}
	defer body.Close()
	data, err := io.ReadAll(io.LimitReader(body, maxEngineJSON+1))
	if err != nil || len(data) > maxEngineJSON || json.Unmarshal(data, target) != nil {
		return errors.New("Docker Engine returned an invalid or oversized inspection result")
	}
	return nil
}

type container struct {
	ID      string            `json:"Id"`
	Labels  map[string]string `json:"Labels"`
	State   string            `json:"State"`
	Status  string            `json:"Status"`
	Created int64             `json:"Created"`
}

type containerDetails struct {
	Config struct {
		Tty          bool
		ExposedPorts map[string]struct{}
	}
	HostConfig      struct{ NetworkMode string }
	NetworkSettings struct {
		Networks map[string]struct {
			NetworkID string
			Aliases   []string
		}
		Ports map[string][]struct{ HostPort string }
	}
	State struct {
		Status   string
		ExitCode int
		Health   *struct{ Status string }
	}
}

func (e engine) containers(ctx context.Context, workspace, project, service string) ([]container, error) {
	labels := []string{workingDirLabel}
	if project != "" {
		labels = append(labels, projectLabel+"="+project)
	}
	if service != "" {
		labels = append(labels, serviceLabel+"="+service)
	}
	filter, err := json.Marshal(map[string][]string{"label": labels})
	if err != nil {
		return nil, err
	}
	var candidates []container
	if err := e.getJSON(ctx, "/containers/json", url.Values{"all": {"1"}, "filters": {string(filter)}}, &candidates); err != nil {
		return nil, err
	}
	var selected []container
	projects := map[string]bool{}
	for _, item := range candidates {
		localProject, localService := item.Labels[projectLabel], item.Labels[serviceLabel]
		if !containerID.MatchString(item.ID) || !projectName.MatchString(localProject) || !serviceName.MatchString(localService) ||
			strings.EqualFold(item.Labels["com.docker.compose.oneoff"], "true") ||
			(project != "" && localProject != project) || (service != "" && localService != service) {
			continue
		}
		dir := item.Labels[workingDirLabel]
		if !filepath.IsAbs(dir) {
			continue
		}
		if filepath.Clean(dir) != workspace {
			physical, err := filepath.EvalSymlinks(dir)
			if err != nil || physical != workspace {
				continue
			}
		}
		projects[localProject] = true
		selected = append(selected, item)
	}
	if len(projects) > 1 {
		var names []string
		for name := range projects {
			names = append(names, name)
		}
		slices.Sort(names)
		return nil, fmt.Errorf("multiple Compose projects in this workspace; specify project: %s", strings.Join(names[:min(12, len(names))], ", "))
	}
	slices.SortFunc(selected, func(a, b container) int {
		if a.Created != b.Created {
			if a.Created > b.Created {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	return selected, nil
}

func (e engine) inspect(ctx context.Context, id string) (containerDetails, error) {
	var details containerDetails
	err := e.getJSON(ctx, "/containers/"+id+"/json", nil, &details)
	return details, err
}

func (e engine) status(ctx context.Context, workspace, project string) (string, error) {
	items, err := e.containers(ctx, workspace, project, "")
	if err != nil {
		return "", err
	}
	if len(items) == 0 {
		return "No local Compose service containers found for this working directory.", nil
	}
	const limit = 16
	var output strings.Builder
	fmt.Fprintf(&output, "Compose project %s · %d container(s)\n", items[0].Labels[projectLabel], len(items))
	for _, item := range items[:min(limit, len(items))] {
		fmt.Fprintf(&output, "%s (%s): %s", item.Labels[serviceLabel], item.ID[:12], safeText(item.Status, 160))
		if details, err := e.inspect(ctx, item.ID); err == nil {
			if details.State.Health != nil {
				fmt.Fprintf(&output, " · health=%s", safeText(details.State.Health.Status, 32))
			}
			if details.State.Status == "exited" || details.State.Status == "dead" {
				fmt.Fprintf(&output, " · exit=%d", details.State.ExitCode)
			}
		} else {
			output.WriteString(" · detailed state unavailable")
		}
		output.WriteByte('\n')
	}
	if len(items) > limit {
		fmt.Fprintf(&output, "Showing %d most recent containers.\n", limit)
	}
	return strings.TrimSpace(output.String()), nil
}

func (e engine) logs(ctx context.Context, workspace, project, service string, tail int) (string, error) {
	items, err := e.containers(ctx, workspace, project, service)
	if err != nil {
		return "", err
	}
	if len(items) == 0 {
		return fmt.Sprintf("No local Compose containers found for service %s in this working directory.", service), nil
	}
	const limit = 3
	var output strings.Builder
	for _, item := range items[:min(limit, len(items))] {
		fmt.Fprintf(&output, "[%s/%s %s]\n", item.Labels[projectLabel], service, item.ID[:12])
		text, err := e.containerLogs(ctx, item.ID, tail)
		if err != nil {
			if len(items) == 1 {
				return "", err
			}
			text = "Logs unavailable: " + err.Error()
		}
		fmt.Fprintln(&output, text)
	}
	if len(items) > limit {
		fmt.Fprintf(&output, "Showing logs for the %d most recent containers.\n", limit)
	}
	return strings.TrimSpace(output.String()), nil
}

func (e engine) containerLogs(ctx context.Context, id string, tail int) (string, error) {
	details, err := e.inspect(ctx, id)
	if err != nil {
		return "", err
	}
	body, err := e.get(ctx, "/containers/"+id+"/logs", url.Values{
		"stdout": {"1"}, "stderr": {"1"}, "timestamps": {"1"}, "tail": {strconv.Itoa(tail)},
	})
	if err != nil {
		return "", err
	}
	defer body.Close()
	return boundedLogs(body, details.Config.Tty)
}
