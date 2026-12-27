// Package backendhttp is what the node's own loopback child backends share:
// the hybrid backend and the remote backend both relay another server's
// response to their client.
package backendhttp

import "net/http"

// CopyHeaders starts the relayed reply: the response's content type and
// Retry-After, then its status.
func CopyHeaders(w http.ResponseWriter, resp *http.Response) {
	for _, k := range []string{"Content-Type", "Retry-After"} {
		if v := resp.Header.Get(k); v != "" {
			w.Header().Set(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
}

// Relay writes a forwarded response to the client: status, content type,
// Retry-After and body, flushed per read so a stream stays live. It closes
// the response's body.
func Relay(w http.ResponseWriter, resp *http.Response) {
	defer resp.Body.Close()
	CopyHeaders(w, resp)
	fl, _ := w.(http.Flusher)
	buf := make([]byte, 32<<10)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return // the client is gone; the deferred close ends the leg
			}
			if fl != nil {
				fl.Flush()
			}
		}
		if rerr != nil {
			return
		}
	}
}
