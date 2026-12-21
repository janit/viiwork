# Remote models

A **remote** model is served by an OpenAI-compatible server that is not a node,
such as a rented GPU behind TLS, a hosted API, or a box you can't or won't put
on the mesh. A node publishes it under the model's name like any other model:
clients ask any node for it, the mesh routes and forwards to it, and it can be
an alias target, a hybrid step or a fusion upstream.

The backend is the node's own binary run as `viiwork remote-backend`, a small
forwarding proxy with no weights and no cards:

- it binds 127.0.0.1 on the port the node assigned, like every backend;
- every `POST /v1/...` goes to the upstream with the body's `model` changed to
  the upstream's name, and the upstream's key added as `Authorization: Bearer`;
- the reply is relayed as it arrives, streams included, with its `model` set
  back to the mesh name;
- it holds `parallel` slots and refuses 429 at once when they are full, so the
  node's routing retries elsewhere before the first byte;
- no request header from the client or the mesh is forwarded (no client key,
  no session or forwarding headers), and only content type and Retry-After
  come back.

## Configure

```yaml
models:
  - name: b200-flash              # the mesh name clients ask for
    engine: remote
    path: https://b200.example.com/v1   # the upstream's base URL (not a file)
    context: 131072               # what the upstream serves per request; you vouch for it
    parallel: 4                   # concurrent requests this node sends it
    remote:
      model: qwen3.8-flash-next   # the upstream's name for it (default: name)
      api_key_env: B200_TOKEN     # variable holding the key (optional)
      header_timeout: 5m          # wait for the upstream's first byte (default 5m)
```

`path` is the base URL that `/chat/completions` is appended to: http or https,
with no credentials, query or fragment in it. Because it is the model's path, a
model that moves to another upstream gets a new performance key and starts its
time-to-first-token score afresh.

**The key never goes in the config file.** `api_key_env` names an environment
variable that the backend reads from the node's environment (a compose
`env_file`, the systemd unit, or the shell). The node refuses to launch the
backend when the variable is unset. Setting it under `models[].env` also works,
but that puts the key back in the file.

## What the node cannot know

- **Context.** `context` is published to the mesh as the floor the router
  honours, and nothing checks it against the upstream. Set it to what the
  upstream really serves per request.
- **Occupancy.** The upstream's load is invisible. The node counts its own
  requests against `parallel`; other clients of the same upstream are not
  counted. An upstream that is full answers 429, and that is relayed.
- **Health.** The backend's `/health` says the proxy is up, not the upstream.
  An unreachable upstream answers each request with 502, before any byte, so
  the node can try another host serving the same name.
- **Energy.** A remote model draws no power on this node. Its energy and cost
  are not counted anywhere in the fleet.
