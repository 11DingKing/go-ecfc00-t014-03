# 祁连山华隆保护站 · 巡护调度与资源占用平台

A self-contained Go backend for the 祁连山华隆保护站 (Qilian Hualong Protection
Station) that lets station dispatchers coordinate patrol groups, patrol vehicles,
fire-watchtower lookouts and patrol terminals. It implements four workflows with
the station's business rules, a timestamp-sorted vehicle-occupancy concurrency
boundary, 30-minute reporting SLA, 50m off-route 漏巡 detection, shift-handover
accountability, and offline-terminal caching with timestamp-ordered backfill and
event-ID dedup.

- Language: **Go 1.26** (stdlib only, no external services or accounts required)
- Default port: **47409**
- Persistence: atomic JSON snapshot under `PATROL_DATA_PATH` (default `data/state.json`)

## Workflows & business rules

| Workflow | Rule enforced |
| --- | --- |
| 巡护任务派发 (task dispatch) | State machine `created→assigned→accepted→in_progress→completed`; off-route track >50m ⇒ `missed` (漏巡) |
| 火情与野生动物异常上报 (reporting) | Fire / rare-anomaly reports must be reported within 30 min (`ReportedAt − EventTime > 30m` ⇒ SLA breach, auto-escalated) |
| 巡护车与物资预约占用 (reservation) | One group per vehicle per time window; concurrent requests sorted by `SubmittedAt`, earliest wins, loser gets a conflict notice + idle-vehicle recommendation; materials register borrower on checkout and write off on return |
| 巡护日志归档与交接班 (handover) | Every unclosed event must carry a 责任人 (responsible owner) and 下一步措施 (next step) before the shift is handed over |
| 离线恢复 (failure recovery) | Terminal events cache locally in no-signal zones; on reconnect they backfill in original-timestamp order and merge by event ID so the desk keeps exactly one record |

## Project layout

```
cmd/server/        main entrypoint: wiring, seed data, graceful shutdown
internal/domain/   task, report, resource, shift — pure domain + state machines + geo math
internal/store/    JSON-snapshot persistence, idempotent report merge, vehicle reservation
internal/app/      application service: orchestration, offline cache, backfill
internal/api/      HTTP handlers (net/http ServeMux, Go 1.22+ patterns)
internal/background/ SLA monitor, missed-patrol checker, backfill processor
```

## Run locally

```bash
go run ./cmd/server            # listens on :47409
# or with overrides:
PATROL_PORT=47409 PATROL_DATA_PATH=/tmp/state.json go run ./cmd/server
```

Health check:

```bash
curl http://localhost:47409/api/health
```

## Main HTTP API

All bodies are JSON. Path values use `{id}`.

### Patrol tasks
- `POST /api/tasks` — dispatch a task `{id, group_id, vehicle_id, waypoints:[{lat,lng}]}`
- `POST /api/tasks/{id}/accept` · `POST /api/tasks/{id}/start` · `POST /api/tasks/{id}/complete`
- `POST /api/tasks/{id}/track` — `{lat,lng,time}` (RFC3339); off-route >50m marks 漏巡
- `GET /api/tasks` · `GET /api/tasks/{id}`

### Reports
- `POST /api/reports` — `{event_id, type:"fire"|"wildlife_anomaly"|"other", reporter_id, content, event_time, reported_at, ...}` (idempotent by `event_id`, SLA evaluated)
- `POST /api/reports/{id}/acknowledge` · `POST /api/reports/{id}/resolve`
- `GET /api/reports` · `GET /api/reports/{id}`

### Vehicles & materials
- `POST /api/vehicles` · `GET /api/vehicles`
- `POST /api/vehicles/reserve` — `{vehicle_id, group_id, start, end, submitted_at}` ⇒ `{granted, conflict, evicted, recommendations}`
- `GET /api/vehicles/{id}/occupations`
- `POST /api/materials` · `GET /api/materials`
- `POST /api/materials/{id}/checkout` — `{borrower_id}` · `POST /api/materials/{id}/return` — `{borrower_id}`

### Shifts
- `POST /api/shifts` — `{id, outgoing}`
- `GET /api/shifts/{id}/open-events` — unclosed events that must be transferred
- `POST /api/shifts/{id}/handover` — `{incoming, assignments:{<event_id>:{responsible,next_step}}}`

### Offline terminals
- `POST /api/terminals/{id}/cache` — buffer `{kind:"report"|"receipt", event_id, origin_time, report, receipt}` while offline
- `POST /api/terminals/{id}/backfill` — replay buffered events by original timestamp, merge by event ID

## Test

```bash
go test -timeout=120s -count=1 ./...
```

Tests cover normal paths, error paths, state transitions, concurrent reservation,
cancellation and failure recovery (offline backfill + dedup + persistence reload),
with no dependency on running external services.

## Engineering gate

```bash
go fmt ./...
go mod tidy
go mod verify
go list -mod=readonly -m all
go build ./...
go test -timeout=120s -count=1 ./...
```

## Docker

Build for the host architecture (final image is `scratch` containing only the
static binary, `EXPOSE 47409`):

```bash
docker build -t patrol:latest .
docker run --rm -p 47409:47409 patrol:latest
```

Cross-build for arm64 / multi-arch (requires buildx):

```bash
# arm64 only
docker buildx build --platform linux/arm64 -t patrol:arm64 --load .
docker run --rm -p 47409:47409 patrol:arm64

# both architectures
docker buildx build --platform linux/amd64,linux/arm64 -t patrol:multi .
```

The container writes its state to `/data/state.json`; mount a volume to persist it
across restarts:

```bash
docker run --rm -p 47409:47409 -v patrol-data:/data patrol:latest
```
