# playback (Go)

Accepts batched play reports and publishes `TrackPlayed` to EventBridge
(contract: [`contracts/events/track-played.v1.schema.json`](../../contracts/events/track-played.v1.schema.json),
API: [`contracts/http/playback.openapi.yaml`](../../contracts/http/playback.openapi.yaml)).
Signed URLs for audio in the media bucket are planned.

```sh
curl -i localhost:8082/plays -H 'X-User-Id: usr_42' -H 'Content-Type: application/json' \
  -d '{"plays":[{"trackId":"trk_0001","playedMs":31000,"startedAt":"'$(date -u -d '-1 min' +%FT%TZ)'"}]}'
```

## Design

- **A play counts** at 30s, or when it played to the end (`completed`). Shorter plays
  are answered as `ignored` and never become events.
- **Event ids are derived, not random.** `eventId` is a UUIDv7 whose timestamp is
  `startedAt` and whose other bits hash `(userId, trackId, startedAt)`. A batch sent
  twice produces the same ids, so the activity service's idempotent write drops the
  copies. That makes "retry the whole batch" correct for both the browser (on 503)
  and this service (after a partial `PutEvents` failure).
- **All or nothing per batch.** One invalid report rejects the batch with 400 before
  anything is published. A publish failure returns 503 with `Retry-After`.
- **Traces cross the bus.** A `TrackPlayed publish` producer span wraps each batch,
  and its context goes into every envelope as `traceparent`.
- **`X-User-Id` is temporary.** There is no authentication yet. The BFF will set the
  user from the session, and browsers will not be trusted with it.

Metric: `playback.plays{result}` with `published`, `ignored`, `rejected`, `failed`.

Layout: `internal/play` is the domain (validation, counting, ids) with a `Publisher`
port; `internal/events` (EventBridge) and `internal/httpapi` are adapters.
The contract test in `internal/events` validates every published `detail` against
the JSON Schema in `contracts/events/`.
