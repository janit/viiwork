package engine

import (
	"context"
	"fmt"
	"net/http"
)

// ProbeOK is Probe for a backend with no load phase: a GET of path that
// answers 200 is ready, any other status is not ready with the status as the
// reason (what names the endpoint there), and only a transport failure is an
// error, which the supervisor treats as a hard failure.
func ProbeOK(ctx context.Context, client *http.Client, addr, path, what string) (Probe, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+path, nil)
	if err != nil {
		return Probe{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return Probe{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return Probe{Ready: true, Progress: -1}, nil
	}
	return Probe{Progress: -1, Reason: fmt.Sprintf("%s returned HTTP %d", what, resp.StatusCode)}, nil
}
