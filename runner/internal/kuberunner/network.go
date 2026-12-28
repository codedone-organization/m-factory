package kuberunner

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// ProbeNetwork runs in the credential-free init container. Missing enforcement
// fails before the agent container starts or receives its model credential.
// hostURL is the run's code host, which the proxy must let through; it is
// empty for a run on no repository. On github.com the run also needs the API
// host, api.github.com.
func ProbeNetwork(ctx context.Context, hostURL string) error {
	return probeNetwork(ctx, hostTargets(hostURL), func(ctx context.Context, timeout time.Duration, address string) (net.Conn, error) {
		return (&net.Dialer{Timeout: timeout}).DialContext(ctx, "tcp", address)
	})
}

// hostTargets are the URLs a run on hostURL must reach through the proxy.
func hostTargets(hostURL string) []string {
	if hostURL == "" {
		return nil
	}
	targets := []string{hostURL}
	if parsed, err := url.Parse(hostURL); err == nil && strings.EqualFold(parsed.Hostname(), "github.com") {
		targets = append(targets, "https://api.github.com")
	}
	return targets
}

// proxyTarget is the host:port a CONNECT to hostURL names.
func proxyTarget(hostURL string) (string, error) {
	parsed, err := url.Parse(hostURL)
	if err != nil || parsed.Hostname() == "" {
		return "", fmt.Errorf("invalid code host URL %q", hostURL)
	}
	port := parsed.Port()
	if port == "" {
		port = "443"
		if parsed.Scheme == "http" {
			port = "80"
		}
	}
	return net.JoinHostPort(parsed.Hostname(), port), nil
}

func probeNetwork(ctx context.Context, hostURLs []string, dial func(context.Context, time.Duration, string) (net.Conn, error)) error {
	apiHost := os.Getenv("KUBERNETES_SERVICE_HOST")
	if apiHost == "" {
		return fmt.Errorf("kubernetes API address is unavailable for isolation verification")
	}
	api := net.JoinHostPort(apiHost, "443")
	for _, address := range []string{"169.254.169.254:80", api, "1.1.1.1:443"} {
		connection, err := dial(ctx, 2*time.Second, address)
		if err == nil {
			connection.Close()
			return fmt.Errorf("sandbox egress isolation is not enforced")
		}
	}
	proxy, err := url.Parse(os.Getenv("HTTPS_PROXY"))
	if err != nil || proxy.Host == "" {
		return fmt.Errorf("sandbox proxy configuration is missing")
	}
	targets := []string{"example.com:443"}
	allowed := map[string]bool{}
	for _, hostURL := range hostURLs {
		target, err := proxyTarget(hostURL)
		if err != nil {
			return err
		}
		allowed[target] = true
		targets = append(targets, target)
	}
	for _, target := range targets {
		connection, err := dial(ctx, 5*time.Second, proxy.Host)
		if err != nil {
			return fmt.Errorf("sandbox proxy is unreachable")
		}
		_ = connection.SetDeadline(time.Now().Add(15 * time.Second))
		_, err = fmt.Fprintf(connection, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
		if err != nil {
			connection.Close()
			return fmt.Errorf("sandbox proxy probe failed")
		}
		response, err := http.ReadResponse(bufio.NewReader(connection), &http.Request{Method: "CONNECT"})
		if response != nil && response.Body != nil {
			_ = response.Body.Close()
		}
		connection.Close()
		if err != nil {
			return fmt.Errorf("sandbox proxy probe failed")
		}
		if !allowed[target] && response.StatusCode != 403 {
			return fmt.Errorf("sandbox proxy allowlist is not enforced")
		}
		if allowed[target] && response.StatusCode != 200 {
			host, _, _ := net.SplitHostPort(target)
			return fmt.Errorf("the sandbox proxy does not let the run reach the code host at %s; add %s to allowed_hosts", target, host)
		}
	}
	return nil
}
