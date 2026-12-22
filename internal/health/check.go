package health

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
)

const maxHealthBodyBytes = 16 << 10

func requestHealth(ctx context.Context, address string) (*http.Response, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("parse health address: %w", err)
	}
	switch host {
	case "", "0.0.0.0", "::":
		host = "127.0.0.1"
	}

	endpoint := url.URL{
		Scheme: "http",
		Host:   net.JoinHostPort(host, port),
		Path:   "/healthz",
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("create health request: %w", err)
	}
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("health request: %w", err)
	}
	return response, nil
}

// Inspect validates the running service's health document. Discard component
// details, hostnames and any unrecognized values at the HTTP boundary.
func Inspect(ctx context.Context, address string) (live, ready, healthy bool, err error) {
	response, err := requestHealth(ctx, address)
	if err != nil {
		return false, false, false, err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, maxHealthBodyBytes+1))
	if err != nil || len(data) > maxHealthBodyBytes || (response.StatusCode != http.StatusOK && response.StatusCode != http.StatusServiceUnavailable) {
		return false, false, false, errors.New("unexpected health response")
	}
	var state struct {
		Status string `json:"status"`
		Live   *bool  `json:"live"`
		Ready  *bool  `json:"ready"`
	}
	if err := json.Unmarshal(data, &state); err != nil || state.Live == nil || state.Ready == nil || state.Status == "" {
		return false, false, false, errors.New("invalid health document")
	}
	return *state.Live, *state.Ready, state.Status == "healthy" && response.StatusCode == http.StatusOK, nil
}

func Check(ctx context.Context, address string) error {
	response, err := requestHealth(ctx, address)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if _, err := io.Copy(io.Discard, io.LimitReader(response.Body, maxHealthBodyBytes)); err != nil {
		return fmt.Errorf("read health response: %w", err)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("health endpoint returned %s", response.Status)
	}
	return nil
}
