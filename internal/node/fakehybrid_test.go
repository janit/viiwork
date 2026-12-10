package node

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"

	"github.com/janit/viiwork/v2/internal/hybrid/backend"
)

// runHybridBackendHelper is the test binary running as the hybrid engine's
// backend (NODE_HELPER=hybrid-backend): it serves the REAL backend
// (internal/hybrid/backend) whose legs are answered by a fake node API on
// loopback, so the node tests exercise the whole path — node, supervisor,
// backend subprocess, rule program — without a GPU and without the legs'
// models existing anywhere.
//
// The fake node API answers the two legs the rules call:
//
//	FAKE_HYBRID_P=<float>      the decision leg's noul (default 0.1)
//	FAKE_HYBRID_CHAT=<text>    the chat leg's reply (default "ok")
//
// The backend's --api points at it, not at the node: the node's own API
// would route the legs to models that do not exist in the test.
func runHybridBackendHelper() {
	args := os.Args[1:]
	rules := argValue(args, "--rules")
	listen := argValue(args, "--listen")
	name := argValue(args, "--name")
	parallel, _ := strconv.Atoi(argValue(args, "--parallel"))

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintln(os.Stderr, "fake hybrid api:", err)
		os.Exit(1)
	}
	p, _ := strconv.ParseFloat(envOr(os.Getenv("FAKE_HYBRID_P"), "0.1"), 64)
	chat := envOr(os.Getenv("FAKE_HYBRID_CHAT"), "ok")
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/systemone", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"answers":{"q":{"type":"noul","noul":%v}}}`, p)
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":%q}}]}`, chat)
	})
	fake := &http.Server{Handler: mux}
	go func() { _ = fake.Serve(ln) }()

	srv, err := backend.New(backend.Config{
		Rules: rules, Name: name, Parallel: parallel,
		API: "http://" + ln.Addr().String(), Listen: listen,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "hybrid backend:", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	runErr := srv.Run(ctx)
	_ = fake.Close()
	if runErr != nil {
		fmt.Fprintln(os.Stderr, "hybrid backend:", runErr)
		os.Exit(1)
	}
}

func envOr(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
