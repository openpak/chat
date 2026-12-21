# Chat Server

OpenPak's Chat Server.

| | |
| --- | --- |
| Network | Neutral: website, phone and console adapters |
| Role | Neutral message store: one Postgres table of messages, the account core's friendship check, and an event for each send |
| Depends on | `account` (account core), PostgreSQL |
| Used by | Website and phone (internal HTTP), console adapters (gRPC) |
| Image | `ghcr.io/openpak/chat` |
| Licence | AGPL-3.0-only |

## What it serves

| Endpoint | What |
| --- | --- |
| Internal HTTP | Website and phone: conversations, history, send, account erasure (`X-Internal-Key`) |
| gRPC `openpak.chat.v1.Chat` | Console adapters: `SendMessage`, `GetMessage`, `ListMessages`, `ListConversations` |

Group sends return an internal message ID for private mentions. See the [group receipt contract](docs/protocol.md#group-send-receipts).

## Run

```sh
set -a; . ./example.env; set +a   # the service reads its settings from the environment
go run ./cmd/chat
```

## Docs

- [Protocol](docs/protocol.md)
- [Deploy](docs/deploy.md)

PRDs: openpak/prds (private)

## Local testing and contributing

Run the clean-checkout check without owner credentials or production access:

```sh
GOWORK=off go vet ./... && GOWORK=off go test -race ./...
```

Use `example.env` and a throwaway local PostgreSQL for local runs; never connect dev runs to production.

- **Quickstart & starter tasks:** [Repository quickstarts](https://docs.openpak.org/contributors/quickstarts/) · [Contributor backlog](https://docs.openpak.org/contributors/backlog/) · [Ports](https://docs.openpak.org/contributors/ports/)
- **Owner & triage:** `core` team · [Issues](https://github.com/openpak/chat/issues) · [CONTRIBUTING.md](https://github.com/openpak/.github/blob/main/CONTRIBUTING.md) · [SECURITY.md](https://github.com/openpak/.github/blob/main/SECURITY.md)

## Licence

AGPL-3.0-only. See [LICENSE](LICENSE).

## Community pilot

Community adds channel posts, private role audiences, moderation reports and
capacity-limited rooms alongside friend messages. It is disabled without the
Pakka settings. See [the protocol](docs/protocol.md#community-pilot) and
[isolated deployment](docs/deploy.md#community-pilot). The console protocols
and direct-message friendship checks are unchanged.

Community pilot access rules require PostgreSQL 15 or newer. See
[protocol](docs/protocol.md) for rule precedence, history and moderation.

Updates accepts reviewed announcements with a separate, optional write key.
The same `X-Publish-Key` credential (`CHAT_COMMUNITY_PUBLISH_KEY`) also serves
`GET` and `POST /internal/community/help-entries` (strictly scoped to public
writable `support` help channels, excluding `bugs` and `suggestions`) so Pakka
can idempotently publish and index official troubleshooting topics across all
localized Help forum channels under `CHAT_PAKKA_ACCOUNT_ID` (defaulting to
`PakkaOfficial`).
See [deployment](docs/deploy.md) for setup and revocation.

Regular Community sends may include a filename and base64 attachment (PNG,
JPEG, UTF-8 TXT or LOG, up to 1 MiB, 25 files per member per rolling day).
Images are re-encoded and limited to 4096 pixels per side and 8 megapixels.
History returns filenames and sizes. The download command checks channel
history, blocks and removal using the post ID. Removal clears the stored file.
Pakka reviews the message text only. Community seeds an always-on `global` channel alongside localized language channels (including `русский`); Help (`support` category) includes `help`, `ayuda`, `ajuda`, `помощь`, and other localized help rooms.

The Platforms category also includes ps2, ps3, ps4, psp, vita, xbox and xbox-360. Community groups use the matching writable platform channel for each game. The host_lobby command requires group_write, a public platform, a nonce, a title in the body and 2–64 slots. It cannot attach files or reply to a post. Existing channel settings are preserved on upgrade.
The Staff group adds tickets, alerts, logs and moderation for moderators and admins. Messages stay in Community. These rooms do not grant website staff privileges or mirror private ticket data.

The Community calendar combines rotation and tournament feeds with
Pakka's read-only special event schedule. See [event setup](docs/deploy.md#community-event-feeds).

### Community links and lobbies

A final line of `openpak://post/<id>` links a message to another regular post. The server validates the source on send and returns reader-specific `previews` keyed by original ID. Missing previews are unavailable. Never cache or quote the excerpt into the destination. The `lobbies` action lists the latest 100 active public Community groups with current membership and capacity. Private channels, expired events and blocked identities are excluded.

The Community activity command targets logs and rechecks membership and channel permissions on every read. Moderators see up to the last 100 audit entries (`actor`, `subject`, `post`, and action `detail` when present, including automated `pakka_ban` actions) only for channels they manage with history. Members with the developer role and history access to development receive a service scope and a Logs shortcut whether development is public or private. This grants no private message history or moderation permissions. Restricted members get neither. The website additionally checks site administrator access before returning account events.

Community mute and unmute accept scope channel (default), category or app. Category targets are resolved from a visible channel and stored separately from individual mutes. Effective muted is true if any layer is on. The additive muted_scopes column is applied on startup.

### Direct message changes

The internal POST /internal/accounts/{account}/messages/{peer}/{id} accepts action and value. Only a text sender may edit or delete. Either friend can use `react_add` and `react_remove` with a single emoji. The legacy `react` command replaces the participant’s set or clears it with an empty value. Deletion clears content and reactions, retaining the ID and deduplication key until erasure. It remains available to the sender after friendship ends. A deletion cannot be edited or reacted to.

Request history with sync=1 and an after revision for changes. Merge by ID and advance only from the ordered history response. The default history cursor remains the message ID. The service serializes writes per pair and applies additive columns at startup. Community schema setup runs only with both Pakka settings configured.

Unread counts are private to the recipient. POST /internal/accounts/{account}/read/{peer} accepts a positive through message ID. It clears only incoming messages up to that point. Existing messages start as read. There is no sender receipt.

A text send can include a positive reply_to ID. The original must be visible, undeleted text in that same pair. The store keeps the ID without duplicating text. Either friend can pin or unpin with the pin and unpin actions. Message deletion clears the pin. Retry keys still work after an original is deleted.

### Private groups

POST /internal/accounts/{account}/groups uses the existing internal key. Actions are list, create, join, decline, leave, close, history, send, read, mute, rename, invite, revoke, remove and transfer. Creation takes a title and two to nine distinct friend IDs. Up to 32 groups and invitations may occupy an account inbox. New tables are created at startup. No additional listeners or credentials are required.

The service checks friendship and messaging permission in both directions. Each join records the latest message ID as a history boundary. Group operations lock the group row and recheck the caller against joined peers. History returns up to 100 lines newest first. Send accepts a 32-digit hex nonce and up to 8192 UTF-8 bytes. The notify list is internal. Do not return it to clients. Owner closure deletes the group. Leaving deletes the participant and their lines. Account erasure covers both.

History includes owner and title. Only the owner receives pending account IDs. Owner actions use title for rename and target for invite, revoke, remove and transfer. Pending invitations count toward the ten-person limit. Revoke works only before acceptance. Removal deletes the participant’s messages. Transfer requires a joined recipient and no pending invitations. The former owner remains a member. Close, leave and decline enforce distinct membership states to reject stale controls. Update clients alongside the service because older clients use leave for all three.

### Group message actions

At startup the existing database user adds message flags, a reply reference and the dm_group_reactions table. No new service, listener or credential is needed. Apply this release before the gateway. A rollback can keep these additive columns and the table.

History accepts pins and a literal case-insensitive query up to 120 characters. Every page and reply preview enforces the requesting participant’s join boundary. Send accepts reply_to. Use message for edit, delete, pin, unpin, react and unreact. Only authors can edit or delete. A deletion keeps the nonce and message marker, clears text, removes reactions and unpins the message. Reactions are unique per message, account and supported emoji. Removing a participant also removes their reactions.

### Private message attachments

DM and group sends accept an optional filename and base64 attachment (one PNG, JPEG, UTF-8 TXT or LOG up to 1 MiB). Images are re-encoded. A blank caption defaults to the filename. History exposes the filename only. Use the authenticated group command `download` with room and message or `download_dm` with peer account in target and message. Only these responses include bytes. Each download rechecks interaction permissions and message scope, including the group join boundary. Caption edits retain the file. Deleting a message clears its attachment.

### Private reaction compatibility

DM and group messages accept up to 20 distinct fully qualified Unicode Emoji 17.0 sequences. At capacity, joining existing reactions remains possible. `internal/service/emoji.txt` contains the fully qualified glyph column in order from [emoji-test.txt](https://www.unicode.org/Public/17.0.0/emoji/emoji-test.txt), under the included Unicode License V3.

The conversation lock protects a space-delimited set in each existing DM reaction column. JSON arrays `sender_reactions` and `recipient_reactions` expose the sets. Singular fields retain the first selection. Group commands remain `react` and `unreact`. Deploy chat before the gateway. Rolling back chat can expose the whole space-delimited set as a single string to older clients.

The authenticated website may set X-Community-Enroll to member on channel list requests. New accounts start without privileged roles. The header must come from the trusted gateway. A JSON command cannot enable enrollment. See [deployment](docs/deploy.md#community-pilot). `GET /internal/community/roster` returns up to 5000 unrestricted enrolled members, and `POST /internal/community/enroll` idempotently batch-enrolls up to 1000 eligible account UUIDs (`{"accounts": [...]}`) without overwriting existing roles or welcome state.

### Private welcome in Updates

The first channel list that creates a new membership enables a private Pakka welcome with setup guides, rules and help. Existing memberships remain unchanged. Choosing **Got it** saves dismissal on the account across web and native clients. Visiting a guide leaves the card available. No greeting is posted to public channels or sent as a DM.

Community channel sends can set `as_pakka` for current admins, developers and moderators with ordinary channel write access. The server projects the configured Pakka identity for readers. The original account remains responsible for blocking, moderation, rate limits and the audit record. Retries must keep the original sender choice. Direct messages, group messages and room creation do not support this option.
