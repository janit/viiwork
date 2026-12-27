// Package nodecli is what the commands that talk to a node's HTTP API share:
// which node a command reaches, and the mesh secret it signs with. It reads
// a config file and the environment and never talks to a node itself.
package nodecli

import (
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"strconv"

	"github.com/janit/viiwork/v2/internal/config"
	"github.com/janit/viiwork/v2/internal/meshauth"
	"github.com/janit/viiwork/v2/internal/plistenv"
)

// secretBytes is the size of a mesh secret.
const secretBytes = 32

// Config is the config a command works from and the node it reaches: the
// file at configPath, or the defaults when that is empty, and node, or this
// machine's API port when that is empty. A file it cannot read or parse is
// reported on stderr with code 2; code is 0 otherwise.
func Config(stderr io.Writer, readFile func(string) ([]byte, error), node, configPath string) (cfg config.Config, addr string, code int) {
	cfg = config.Defaults()
	if configPath != "" {
		data, err := readFile(configPath)
		if err != nil {
			fmt.Fprintf(stderr, "reading %s: %v\n", configPath, err)
			return cfg, "", 2
		}
		parsed, err := config.Parse(data)
		if err != nil {
			fmt.Fprintf(stderr, "%s: %v\n", configPath, err)
			return cfg, "", 2
		}
		cfg = *parsed
	}
	if node == "" {
		node = net.JoinHostPort("127.0.0.1", strconv.Itoa(cfg.API.Port))
	}
	return cfg, node, 0
}

// SecretEnv is the name of the variable holding the mesh secret: the
// --secret-env flag, else the config's mesh.secret_env, else the default.
func SecretEnv(cfg config.Config, flag string) string {
	if flag != "" {
		return flag
	}
	if cfg.Mesh.SecretEnv != "" {
		return cfg.Mesh.SecretEnv
	}
	return config.DefaultMeshSecretEnv
}

// Secret is the value of envName: from the environment, else from a Mac
// install's LaunchAgent plist when there is one.
func Secret(lookup func(string) (string, bool), readFile func(string) ([]byte, error), plist, envName string) (string, bool) {
	v, ok := lookup(envName)
	if (!ok || v == "") && plist != "" {
		if data, err := readFile(plist); err == nil {
			v, ok = plistenv.Value(data, envName)
		}
	}
	return v, ok
}

// Signer signs a command's requests with the mesh secret value, which came
// from envName, as viiwork-cli@<hostname>. A value that is not a mesh secret
// is reported on stderr with code 2.
func Signer(stderr io.Writer, envName, value string, hostname func() (string, error)) (*meshauth.Signer, int) {
	secret, err := base64.StdEncoding.DecodeString(value)
	if err != nil || len(secret) != secretBytes {
		fmt.Fprintf(stderr, "%s must be the standard base64 encoding of a %d-byte mesh secret\n", envName, secretBytes)
		return nil, 2
	}
	host, err := hostname()
	if err != nil || host == "" {
		host = "unknown"
	}
	signer, err := meshauth.NewSigner(secret, "viiwork-cli@"+host)
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", envName, err)
		return nil, 2
	}
	return signer, 0
}
