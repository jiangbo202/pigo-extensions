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
	"strings"
	"time"

	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

type cluster struct {
	config settings
	url    *url.URL
	client *http.Client
}

func trustedURL(raw string) (*url.URL, error) {
	endpoint, err := url.Parse(raw)
	if err != nil || endpoint.Hostname() == "" || endpoint.User != nil ||
		endpoint.RawQuery != "" || endpoint.Fragment != "" {
		return nil, errors.New("expected a trusted HTTPS endpoint")
	}
	ip := net.ParseIP(endpoint.Hostname())
	if endpoint.Scheme != "https" && !(endpoint.Scheme == "http" && ip != nil && ip.IsLoopback()) {
		return nil, errors.New("endpoint must use HTTPS, or HTTP on a numeric loopback address")
	}
	return endpoint, nil
}

func openCluster(config settings) (cluster, error) {
	var c cluster
	raw, err := clientcmd.LoadFromFile(config.Kubeconfig)
	if err != nil {
		return c, errors.New("cannot load the configured kubeconfig")
	}
	if clientcmd.ResolveLocalPaths(raw) != nil {
		return c, errors.New("cannot resolve the configured kubeconfig credential paths")
	}
	selected := raw.Contexts[config.Context]
	if selected == nil {
		return c, errors.New("configured Kubernetes context was not found")
	}
	credentials := raw.AuthInfos[selected.AuthInfo]
	if credentials != nil && (credentials.Exec != nil || credentials.AuthProvider != nil) {
		return c, errors.New("this extension requires a kubeconfig with direct credentials; exec and auth-provider are disabled")
	}
	options := &clientcmd.ConfigOverrides{CurrentContext: config.Context}
	connection, err := clientcmd.NewNonInteractiveClientConfig(*raw, config.Context, options, nil).ClientConfig()
	if err != nil {
		return c, errors.New("cannot initialize the configured Kubernetes context")
	}
	endpoint, err := trustedURL(connection.Host)
	if err != nil || connection.Insecure || connection.Proxy != nil {
		return c, errors.New("Kubernetes requires a verified HTTPS endpoint or numeric loopback HTTP, without a kubeconfig proxy")
	}
	connection.Timeout = 4 * time.Second
	client, err := rest.HTTPClientFor(connection)
	if err != nil {
		return c, errors.New("cannot initialize Kubernetes TLS or credentials")
	}
	return cluster{config: config, url: endpoint, client: withoutRedirects(client)}, nil
}

func withoutRedirects(client *http.Client) *http.Client {
	return &http.Client{Transport: client.Transport, Timeout: client.Timeout, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
}

func (c cluster) scope() string {
	return fmt.Sprintf("Context %s · namespace %s", safeText(c.config.Context, 128), c.config.Namespace)
}

func (c cluster) namespaced(api, resource string) string {
	return api + "/namespaces/" + c.config.Namespace + "/" + resource
}

func get(ctx context.Context, client *http.Client, base *url.URL, path string, params url.Values, limit int) ([]byte, bool, error) {
	endpoint := base.JoinPath(path)
	endpoint.RawQuery = params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, false, errors.New("invalid read request")
	}
	response, err := client.Do(req)
	if err != nil {
		return nil, false, errors.New("read failed or timed out")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("HTTP %d", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, int64(limit)+1))
	if err != nil {
		return nil, false, errors.New("could not read the complete response")
	}
	return data[:min(limit, len(data))], len(data) > limit, nil
}

func getJSON(ctx context.Context, client *http.Client, base *url.URL, path string, params url.Values, dest any) error {
	data, clipped, err := get(ctx, client, base, path, params, 2<<20)
	if err != nil {
		return err
	}
	if clipped || json.Unmarshal(data, dest) != nil {
		return errors.New("unexpected or oversized API response")
	}
	return nil
}

func (c cluster) json(ctx context.Context, path string, params url.Values, dest any) error {
	return getJSON(ctx, c.client, c.url, path, params, dest)
}

func partial(out *strings.Builder, label string, err error) {
	fmt.Fprintf(out, "%s unavailable (%v)\n", label, err)
}
