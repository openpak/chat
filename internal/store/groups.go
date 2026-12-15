package store

const groupSchema = `
CREATE TABLE IF NOT EXISTS dm_groups (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), owner uuid NOT NULL, title text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS dm_participants (
 room uuid REFERENCES dm_groups ON DELETE CASCADE,
 account uuid NOT NULL, joined boolean NOT NULL DEFAULT false,
 joined_after bigint NOT NULL DEFAULT 0, seen bigint NOT NULL DEFAULT 0,
 muted boolean NOT NULL DEFAULT false,
 PRIMARY KEY (room,account)
);
CREATE INDEX IF NOT EXISTS dm_participant_inbox ON dm_participants(account);
CREATE INDEX IF NOT EXISTS dm_owned ON dm_groups(owner);
CREATE TABLE IF NOT EXISTS dm_group_messages (
 id bigserial PRIMARY KEY, room uuid NOT NULL,
 author uuid NOT NULL, body text NOT NULL, nonce text NOT NULL,
 sent_at timestamptz NOT NULL DEFAULT now(),
 FOREIGN KEY(room,author) REFERENCES dm_participants(room,account) ON DELETE CASCADE,
 UNIQUE(room,author,nonce)
);
CREATE INDEX IF NOT EXISTS dm_history ON dm_group_messages(room,id);

ALTER TABLE dm_group_messages
 ADD COLUMN IF NOT EXISTS filename TEXT NOT NULL DEFAULT '',
 ADD COLUMN IF NOT EXISTS attachment BYTEA,
 ADD COLUMN IF NOT EXISTS edited boolean NOT NULL DEFAULT false,
 ADD COLUMN IF NOT EXISTS deleted boolean NOT NULL DEFAULT false,
 ADD COLUMN IF NOT EXISTS pinned boolean NOT NULL DEFAULT false,
 ADD COLUMN IF NOT EXISTS reply_to bigint;
CREATE TABLE IF NOT EXISTS dm_group_reactions (
 message bigint REFERENCES dm_group_messages(id) ON DELETE CASCADE,
 room uuid NOT NULL, account uuid NOT NULL, emoji text NOT NULL,
 PRIMARY KEY(message,account,emoji),
 FOREIGN KEY(room,account) REFERENCES dm_participants(room,account) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS dm_group_reactors ON dm_group_reactions(room,account);
`
