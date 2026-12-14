package store

const communitySchema = `
CREATE TABLE IF NOT EXISTS community_members (
 account uuid PRIMARY KEY, roles text[] NOT NULL DEFAULT '{}',
 restricted_until timestamptz);
CREATE TABLE IF NOT EXISTS community_channels (
 slug text PRIMARY KEY, audience text[] NOT NULL DEFAULT '{}',
 readonly boolean NOT NULL DEFAULT false);
INSERT INTO community_channels(slug,audience,readonly) VALUES
 ('updates','{}',true),('english','{}',false),('deutsch','{}',false),
 ('español','{}',false),('français','{}',false),('italiano','{}',false),
 ('português','{}',false),('mario-kart','{}',false),('splatoon','{}',false),
 ('minecraft','{}',false),('openmaker','{}',false),
 ('development','{developer,tester}',false),('staff','{moderator}',false)
 ON CONFLICT DO NOTHING;
CREATE TABLE IF NOT EXISTS community_posts (
 id bigserial PRIMARY KEY, channel text NOT NULL REFERENCES community_channels,
 author uuid NOT NULL REFERENCES community_members ON DELETE CASCADE,
 body text NOT NULL, nonce text NOT NULL, created timestamptz NOT NULL DEFAULT now(),
 removed boolean NOT NULL DEFAULT false, screened boolean NOT NULL DEFAULT false,
 capacity integer NOT NULL DEFAULT 0 CHECK(capacity BETWEEN 0 AND 64),
 expires timestamptz, reply bigint REFERENCES community_posts ON DELETE SET NULL,
 UNIQUE(author,nonce));
ALTER TABLE community_posts ADD COLUMN IF NOT EXISTS assess_after timestamptz;
ALTER TABLE community_posts ADD COLUMN IF NOT EXISTS review text NOT NULL DEFAULT '';
ALTER TABLE community_posts ADD COLUMN IF NOT EXISTS pinned boolean NOT NULL DEFAULT false;
CREATE TABLE IF NOT EXISTS community_reactions (
 post bigint REFERENCES community_posts ON DELETE CASCADE,
 account uuid REFERENCES community_members ON DELETE CASCADE, PRIMARY KEY(post,account));
CREATE INDEX IF NOT EXISTS community_history ON community_posts(channel,id DESC);
CREATE INDEX IF NOT EXISTS community_pending ON community_posts(id) WHERE NOT screened;
CREATE TABLE IF NOT EXISTS community_attendees (
 post bigint REFERENCES community_posts ON DELETE CASCADE,
 account uuid REFERENCES community_members ON DELETE CASCADE, PRIMARY KEY(post,account));
CREATE TABLE IF NOT EXISTS community_reads (
 account uuid REFERENCES community_members ON DELETE CASCADE,
 channel text REFERENCES community_channels, cursor bigint NOT NULL, muted boolean NOT NULL DEFAULT false,
 PRIMARY KEY(account,channel));
CREATE TABLE IF NOT EXISTS community_reports (
 post bigint REFERENCES community_posts ON DELETE CASCADE,
 reporter uuid REFERENCES community_members ON DELETE CASCADE, PRIMARY KEY(post,reporter));
ALTER TABLE community_members ADD COLUMN IF NOT EXISTS last_incident timestamptz;
CREATE TABLE IF NOT EXISTS community_notices (
 post bigint PRIMARY KEY REFERENCES community_posts ON DELETE CASCADE,
 account uuid NOT NULL REFERENCES community_members ON DELETE CASCADE,
 category text NOT NULL, issued timestamptz NOT NULL, strikes integer NOT NULL,
 hours integer NOT NULL, status text NOT NULL DEFAULT 'issued');
CREATE INDEX IF NOT EXISTS community_inbox ON community_notices(account,issued);
CREATE TABLE IF NOT EXISTS community_audit (
 id bigserial PRIMARY KEY, actor uuid REFERENCES community_members ON DELETE SET NULL,
 action text NOT NULL, subject uuid REFERENCES community_members ON DELETE SET NULL,
 post bigint, channel text, created timestamptz NOT NULL DEFAULT now());
`
