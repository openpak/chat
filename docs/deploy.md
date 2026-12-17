# Deploy: chat

Ports: 20130 HTTP, 20131 gRPC, 20132 metrics — block 20130 of `ports.md`.
Health: `GET /healthz` on 20130.

## Tests

```sh
podman run -d --name openpak-chat-test -e POSTGRES_PASSWORD=test -e POSTGRES_DB=chat \
  -p 54329:5432 docker.io/library/postgres:18-alpine
CHAT_TEST_DATABASE_URL='postgres://postgres:test@127.0.0.1:54329/chat?sslmode=disable' \
  go test -race ./...
```

## Deploying

Pushes to `main` publish `ghcr.io/openpak/chat:latest` (and `:sha-<short>`);
`v*` tags also publish versioned tags. Needs
Postgres (`chat` database) and the core's address + internal key. Nothing
else — no object storage, no MongoDB.

## Graceful shutdown

Send `SIGTERM` or `SIGINT` and allow at least 10 seconds before a forced stop.
The process drains the HTTP, gRPC and metrics listeners for up to six seconds.
Connections still open at the deadline are closed. A normal stop exits with
status zero. Check the logs for interrupted requests before retrying a write.

## Community pilot

Use an isolated test database and synthetic messages. The additive schema is
installed at boot. Start the compatible Pakka build with its moderation monitor
enabled and an explicit ingest key. Set CHAT_PAKKA_URL to the private Pakka
origin without a trailing slash and CHAT_PAKKA_KEY to that key. Keep it
distinct from the website's internal key. Omit either value to disable Community
and its worker. Do not mix pilot and non-pilot replicas.

For invitation-only membership, provision test UUIDs in community_members(account, roles).
The default role array is empty. Provision the first admin out of band with
the admin role. Only enrolled accounts can access channels. The website also
checks eligibility on each request. Use the website to grant developer, tester,
moderator, publisher or custom roles to other members. Access changes take
effect on the next request. The admin role sees every channel.

Before a test, verify a synthetic post produces a completed assessment, and an
unavailable monitor leaves work pending. Check the count and age of unscreened,
nonremoved community_posts. A failed claim retries after two minutes. Flags
are visible to authorised staff in the original channel. Use the human review
path for moderation. A moderator may remove a post or dismiss a report. Automatic
sanctions, public pilot retention policy and production rollout are pending.
Disable the pilot and destroy the test database at the end of the exercise.

For isolated policy simulation set CHAT_WARNING_START to an RFC3339 instant.
Messages predating it never trigger automatic warnings. Leave it empty for
review-only operation. Verify private delivery, the 14-day warning window,
timed restrictions, appeals and reversals with synthetic accounts. Set
CHAT_POLICY_TEST_DATABASE_URL to a second disposable PostgreSQL database when
running the policy tests. Do not enable live enforcement before approval of
the multilingual notice, independent appeal coverage and retention rules.

Set CHAT_COMMUNITY_PAUSED=1 and restart chat to stop new posts, reactions
and room joins independently of the moderation worker. Keep the two Pakka
settings configured. History, reports, staff review, notices, room departures
and appeals remain available. Reset to 0 and restart to resume posting.

### Community event feeds

For pilot installations running PostgreSQL 15+, set CHAT_MK8_URL (Wii U),
CHAT_MK8D_URL (Switch) and CHAT_SPLAT3_URL (Splatoon 3) to trusted internal
read-only service origins. Omit the API path. Each origin can be disabled
independently. The worker requests /api/v1/tournaments?official=true&limit=20
or /api/v1/schedule.json every minute with a four-second timeout per source.
It sends no member credentials and refuses redirects. Snapshot data older
than two minutes is suppressed. Test feed failure before opening rooms.
The worker also calls GET /v1/community/calendar on CHAT_PAKKA_URL using
CHAT_PAKKA_KEY. Update Pakka first. Keep its Splatfest and event watchers
configured. No game administration key is required by chat. Special events
use the splatoon and switch channels and respect history access.
The existing ten-minute cleanup loop removes expired reminder rows.

### Reviewed announcements

Set CHAT_COMMUNITY_PUBLISH_KEY to a dedicated random secret shared only
with the Pakka publisher. Keep the route internal. Leave the key empty to
disable writes. Reusing the internal API key disables this endpoint too.
Verify a second staff account can approve a test bulletin and that retrying
the same revision leaves a single entry. Clear the publish key and restart
to revoke writes. Existing bulletins remain readable.

The same dedicated publisher key authorizes Pakka to read
`GET /internal/community/calendar` using `X-Publish-Key`. Keep this endpoint
private. With Community enabled, verify the publisher receives the current
public game schedule without member reminders. A missing or invalid key
returns 404. A paused service, missing snapshot or snapshot two minutes
old or older returns 503. Treat an unavailable feed as unknown and preserve
existing discussions. Clearing the publish key disables this read as well.

With COMMUNITY_OPEN_ENROLLMENT=1 on the website, the first eligible list request creates ordinary membership transactionally. Existing sanctions and roles survive. Keep the chat API private and accept only trusted internal authentication. Turn off open enrollment at the gateway to return to its explicit account list.

### Community staff roles

The website can read `GET /internal/community/staff-roles` with the internal
chat key. Keep it on the private network with the other Community routes.
The response maps account IDs to current staff roles only. Never proxy it
to clients or log the response. The site rechecks eligibility and replaces
account IDs with issuer-specific subjects before passing roles to Fluxer.

The endpoint requires Community to be enabled. It returns an empty mapping
when paused. It skips restricted accounts, custom roles and users without
the necessary private channel access. To verify a role change, remove the
test user's private channel history permission and check that the matching
role disappears on the next read. An outage can remove synchronized roles
until checks succeed again.

Console-only deployments skip Community reminder cleanup. The reminder worker runs only when both Pakka settings enable the Community schema.
