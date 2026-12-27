package update

import (
	"context"
	"net/http"
	"time"

	"github.com/janit/viiwork/v2/internal/config"
	"github.com/janit/viiwork/v2/internal/parrot"
)

// DownloadClient fetches from GitHub: through HTTPS_PROXY when one is set,
// and never waiting forever for a server that accepted the connection but
// sends nothing.
func DownloadClient() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.ResponseHeaderTimeout = time.Minute
	return &http.Client{Transport: tr}
}

// ParrotLocal is a Stager's Local for the viiwork-parrot the config at
// cfgPath names, the same parrot as the node's; nil when it names none.
func ParrotLocal(cfgPath string) func(ctx context.Context, version string) (string, error) {
	api, err := config.PeekParrotAPI(cfgPath)
	if err != nil {
		return nil
	}
	pc := parrot.New(api)
	return func(ctx context.Context, version string) (string, error) {
		return pc.AwaitRelease(ctx, config.UpdateRepo(), version, nil, parrot.Await{})
	}
}
