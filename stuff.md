
## Getting Started

```bash
cd synthetic-monitoring-api

# Provide a JSON file describing tenants, probes, probe tokens and checks.
# An example is available at data/example.json.

go run ./cmd/synthetic-monitoring-api \
  --data ./data/example.json \
  --grpc-listen :4031 \
  --http-listen :8080

# Point a synthetic monitoring agent at the gRPC endpoint.
synthetic-monitoring-agent \
  -api-server-address localhost:4031 \
  -api-token <probe-token>

# Manage configuration through the HTTP API.
curl http://localhost:8080/api/v1/checks
```

## HTTP Administration API

All requests and responses use JSON. POST and PUT endpoints accept payloads that
match the protobuf structures from
`github.com/grafana/synthetic-monitoring-agent/pkg/pb/synthetic_monitoring`, with
minor additions:

- Probes accept an additional `token` field used for authentication.
- Entity identifiers are optional on POST; the server will assign a new ID if
  omitted.

### Endpoints

| Method | Path                 | Description                    |
| ------ | -------------------- | ------------------------------ |
| GET    | `/healthz`           | Liveness check                  |
| GET    | `/api/v1/tenants`    | List tenants                    |
| POST   | `/api/v1/tenants`    | Create or update a tenant       |
| GET    | `/api/v1/tenants/{id}` | Retrieve tenant details       |
| PUT    | `/api/v1/tenants/{id}` | Replace tenant details        |
| DELETE | `/api/v1/tenants/{id}` | Remove a tenant               |
| GET    | `/api/v1/probes`     | List probes                     |
| POST   | `/api/v1/probes`     | Create or update a probe        |
| GET    | `/api/v1/probes/{id}` | Retrieve probe details        |
| PUT    | `/api/v1/probes/{id}` | Replace probe details         |
| DELETE | `/api/v1/probes/{id}` | Remove a probe                |
| GET    | `/api/v1/checks`     | List checks                     |
| POST   | `/api/v1/checks`     | Create or update a check        |
| GET    | `/api/v1/checks/{id}` | Retrieve check details        |
| PUT    | `/api/v1/checks/{id}` | Replace check details         |
| DELETE | `/api/v1/checks/{id}` | Remove a check                |

### Configuration Reference

All configuration payloads reuse the protobuf structures from
`pkg/pb/synthetic_monitoring`. When serialised as JSON the field names match the
proto field names in camelCase (e.g. `tenantId`, `basicMetricsOnly`).

#### Tenant Object

```
{
  "id": 1,              // optional on POST, assigned if omitted
  "orgId": 123,
  "stackId": 456,
  "metricsRemote": {
    "name": "metrics",
    "url": "https://prom.example.com/api/prom",
    "username": "tenant-123",
    "password": "secret"
  },
  "eventsRemote": {
    "name": "logs",
    "url": "https://loki.example.com/loki/api/v1",
    "username": "tenant-123",
    "password": "secret"
  },
  "limits": {
    "maxChecks": 200,
    "maxScriptedChecks": 50,
    "maxMetricLabels": 30,
    "maxLogLabels": 15,
    "maxBrowserChecks": 5
  },
  "costAttributionLabels": ["team", "service"]
}
```

#### Probe Object

```
{
  "id": 1,               // optional on POST
  "tenantId": 1,
  "name": "public-eu",
  "region": "EMEA",
  "latitude": 52.52,
  "longitude": 13.405,
  "public": true,
  "labels": [
    {"name": "colo", "value": "ber"},
    {"name": "provider", "value": "aws"}
  ],
  "token": "probe-auth-token"   // HTTP payload only; stored as a mapping
}
```

#### Check Object

```
{
  "id": 10,                // optional on POST
  "tenantId": 1,
  "target": "https://example.com",
  "job": "website",
  "frequency": 60000,       // milliseconds
  "timeout": 15000,         // milliseconds
  "enabled": true,
  "basicMetricsOnly": false,
  "labels": [
    {"name": "env", "value": "prod"}
  ],
  "probes": [1, 2],         // probe IDs that should run the check
  "settings": {
    "http": { ... }         // exactly one check type must be set
  }
}
```

##### Check Settings by Type

- **Ping (`settings.ping`)**
  - `ipVersion`: `0` (Any), `1` (IPv4), `2` (IPv6)
  - `sourceIpAddress`: optional source IP override
  - `payloadSize`: ICMP payload size bytes
  - `dontFragment`: set IP DF flag
  - `packetCount`: number of ping packets

- **HTTP (`settings.http`)**
  - `method`: one of `GET`, `POST`, etc.
  - `headers`: array of `"Header-Name: value"` strings
  - `body`: request body string
  - `noFollowRedirects`: disable redirects
  - `tlsConfig`: optional TLS settings (`insecureSkipVerify`, client certs)
  - `basicAuth`, `bearerToken`, `oauth2Config`: authentication helpers
  - `proxyURL`, `proxyConnectHeaders`: proxy configuration
  - Validation fields: `validStatusCodes`, `failIfBodyMatchesRegexp`, etc.
  - Custom: `cacheBustingQueryParamName`, `secretManagerEnabled`

- **DNS (`settings.dns`)**
  - `server`: DNS server host (target of the check)
  - `port`: typically `53`
  - `recordType`: e.g. `A`, `AAAA`, `MX`
  - `protocol`: `TCP` or `UDP`
  - `validate*` fields: expected/forbidden record patterns

- **TCP (`settings.tcp`)**
  - `tls`: enable TLS
  - `tlsConfig`: TLS settings when `tls` or `queryResponse.startTLS` true
  - `queryResponse`: array of send/expect byte sequences (base64 encoded)

- **Traceroute (`settings.traceroute`)**
  - `maxHops`, `maxUnknownHops`, `ptrLookup`, `hopTimeout`

- **Scripted (`settings.scripted`)**
  - `script`: raw k6 JavaScript payload (base64 when encoded as JSON)
  - The agent executes the script via the configured k6 runner

- **MultiHTTP (`settings.multihttp`)**
  - `entries`: list of sequential HTTP requests
    - `request`: method, URL, headers, query fields, body
    - `assertions`: response matching rules (text/JSON/regex)
    - `variables`: extract data for later requests
  - `logResponses`: whether to capture bodies in logs

- **gRPC (`settings.grpc`)**
  - `service`: fully-qualified service/method
  - `tls`: enable TLS and optional `tlsConfig`

- **Browser (`settings.browser`)**
  - `script`: Playwright-based script executed by k6 browser runner

Only one of the above sections should be present inside `settings`.

### Probe Tokens

Probe authentication tokens are represented separately inside the JSON data file
and the HTTP payloads. When bootstrapping from JSON the `probeTokens` object maps
probe IDs to token strings. When using the HTTP API include the token in the
request body:

```
POST /api/v1/probes
{
  "probe": { ... },
  "token": "probe-auth-token"
}
```

Tokens are stored as-is; ensure you generate sufficiently random strings for
production usage.

## Example Data

The `data/example.json` file contains a ready-to-use configuration that matches
the structure expected by the server. It defines a single tenant, probe, token,
and check that exercises the multi-http probe type.

## Limitations and Next Steps

This implementation keeps all state in memory. In a production deployment you
would typically back the store with a persistent database (PostgreSQL,
CockroachDB, etc.) and replace the watcher implementation with a distributed
message bus. Nevertheless, the current design provides a solid foundation for
experimentation and can serve as a blueprint for a more advanced deployment.


