# Local Testing Setup

This guide explains how to run Loki and Mimir locally for testing the synthetic monitoring API and agent.

## Quick Start

### Option 1: Simple Setup (Prometheus + Loki)

For the easiest local testing:

1. **Start the services:**
   ```bash
   docker-compose -f docker-compose-simple.yml up -d
   ```

2. **Update `example-local.json`** to use Prometheus:
   ```json
   "metricsRemote": {
     "url": "http://localhost:9090/api/v1",
     "username": "",
     "password": ""
   }
   ```

3. **Start the API and agent** as described below.


3. **Start the API server** with the local configuration:
   ```bash
   go run ./cmd/monito \
     --data ./data/example-local.json \
     --grpc-listen :4031 \
     --http-listen :8080
   ```

4. **Start the agent** pointing to your local API:
   ```bash
   synthetic-monitoring-agent \
     -api-server-address localhost:4031 \
     -api-token local-probe-token \
     -api-insecure \
     -debug \
     -verbose
   ```

## Services

### Option 1: Prometheus (Simple Setup)
- **Remote Write**: `http://localhost:9090/api/v1` (agent appends `/push`)
- **Query Endpoint**: `http://localhost:9090/api/v1/query`
- **Web UI**: `http://localhost:9090`

Prometheus 2.33+ supports remote write receiver. No authentication needed for local testing.

### Option 2: Mimir (Full Setup)
- **Remote Write**: `http://localhost:8080/api/v1` (agent appends `/push`)
- **Query Endpoint**: `http://localhost:9009/prometheus/api/v1/query`
- **Console**: N/A (use Grafana)

Mimir accepts Prometheus remote write protocol. The agent will push metrics here.

### Loki (Logs)
- **Push Endpoint**: `http://localhost:3100/loki/api/v1/push`
- **Query Endpoint**: `http://localhost:3100/loki/api/v1/query`

Loki accepts logs via the push API. The agent will send check execution logs here.

### Grafana (Visualization)
- **URL**: `http://localhost:3000`
- **Login**: Anonymous (enabled for testing)

Add data sources:
- **Mimir**: `http://mimir:9009` (use service name from docker network)
- **Loki**: `http://loki:3100`

### MinIO (Storage Backend)
- **Console**: `http://localhost:9001`
- **Credentials**: `minioadmin` / `minioadmin`

MinIO provides S3-compatible storage for Mimir. You typically don't need to interact with it directly.

## Configuration

The `data/example-local.json` file is pre-configured with:
- Mimir push endpoint: `http://localhost:8080/api/v1/push`
- Loki push endpoint: `http://localhost:3100/loki/api/v1/push`
- A test probe token: `local-probe-token`

## Verifying Data

### Check Metrics

**If using Prometheus:**
```bash
# Query metrics
curl 'http://localhost:9090/api/v1/query?query=probe_success'

# List all metrics
curl 'http://localhost:9090/api/v1/label/__name__/values'
```

**If using Mimir:**
```bash
# Query metrics via Mimir's Prometheus API
curl 'http://localhost:9009/prometheus/api/v1/query?query=probe_success'

# List all metrics
curl 'http://localhost:9009/prometheus/api/v1/label/__name__/values'
```

### Check Loki Logs

```bash
# Query logs
curl -G -s "http://localhost:3100/loki/api/v1/query_range" \
  --data-urlencode 'query={job="demo"}' \
  --data-urlencode 'start=1699000000000000000' \
  --data-urlencode 'end=1699003600000000000' | jq
```

### Using Grafana

1. Open `http://localhost:3000`
2. Go to **Configuration** → **Data Sources**
3. Add **Prometheus** (or **Mimir**) data source:
   - **Prometheus**: URL: `http://prometheus:9090` (or `http://localhost:9090` if not using docker network)
   - **Mimir**: URL: `http://mimir:9009`
   - Access: Server (default)
4. Add **Loki** data source:
   - URL: `http://loki:3100` (or `http://localhost:3100`)
   - Access: Server (default)
5. Create dashboards to visualize:
   - `probe_success` - check success rate
   - `probe_duration_seconds` - check latency
   - `sm_check_info` - check metadata
   - Logs from Loki with label `job="demo"`

## Troubleshooting

### Services won't start
```bash
# Check logs
docker-compose logs mimir
docker-compose logs loki

# Restart services
docker-compose restart
```

### No data appearing
1. Verify the agent is connected:
   ```bash
   curl http://localhost:8080/api/v1/checks
   ```

2. Check agent logs for connection errors

3. Verify endpoints are correct in `example-local.json`:
   - **Prometheus**: `http://localhost:9090/api/v1` (agent appends `/push`)
   - **Mimir**: `http://localhost:8080/api/v1` (agent appends `/push`)
   - **Loki**: `http://localhost:3100/loki/api/v1` (agent appends `/push`)

### Port conflicts
If ports are already in use, edit `docker-compose.yml` to change:
- Mimir: `8080` → another port
- Loki: `3100` → another port
- Grafana: `3000` → another port

Then update `example-local.json` accordingly.

## Cleanup

```bash
# Stop and remove containers
docker-compose down

# Remove volumes (deletes all data)
docker-compose down -v
```

## URL Configuration Notes

**Important**: The agent automatically appends `/push` to the URL you provide!

- If you configure: `"url": "http://localhost:9090/api/v1"`
- The agent will POST to: `http://localhost:9090/api/v1/push`

For Loki, the agent also appends `/push`:
- Configure: `"url": "http://localhost:3100/loki/api/v1"`
- Agent POSTs to: `http://localhost:3100/loki/api/v1/push`

This matches how Grafana Cloud structures their endpoints.

