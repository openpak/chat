package store

const communitySchema = `
CREATE TABLE IF NOT EXISTS community_members (
 account uuid PRIMARY KEY, roles text[] NOT NULL DEFAULT '{}',
 restricted_until timestamptz);
ALTER TABLE community_members ADD COLUMN IF NOT EXISTS welcome_pending boolean NOT NULL DEFAULT false;
ALTER TABLE community_members ADD COLUMN IF NOT EXISTS muted_scopes text[] NOT NULL DEFAULT '{}';
CREATE TABLE IF NOT EXISTS community_channels (
 slug text PRIMARY KEY, audience text[] NOT NULL DEFAULT '{}',
 readonly boolean NOT NULL DEFAULT false);
INSERT INTO community_channels(slug,audience,readonly) VALUES
 ('updates','{}',true),('global','{}',false),('english','{}',false),('deutsch','{}',false),
 ('español','{}',false),('français','{}',false),('italiano','{}',false),
 ('português','{}',false),('日本語','{}',false),('한국어','{}',false),
 ('polski','{}',false),('nederlands','{}',false),('русский','{}',false),
 ('mario-kart','{}',false),('splatoon','{}',false),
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
ALTER TABLE community_posts ADD COLUMN IF NOT EXISTS as_pakka boolean NOT NULL DEFAULT false;
ALTER TABLE community_posts ADD COLUMN IF NOT EXISTS filename text NOT NULL DEFAULT '';
ALTER TABLE community_posts ADD COLUMN IF NOT EXISTS attachment bytea;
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
ALTER TABLE community_channels ADD COLUMN IF NOT EXISTS category text NOT NULL DEFAULT 'community';
ALTER TABLE community_channels ADD COLUMN IF NOT EXISTS slow_seconds integer NOT NULL DEFAULT 0;
CREATE TABLE IF NOT EXISTS community_rules (
 scope text NOT NULL, location text NOT NULL, role text NOT NULL DEFAULT '',
 member uuid REFERENCES community_members ON DELETE CASCADE,
 capability text NOT NULL, allowed boolean NOT NULL,
 CHECK ((member IS NULL) <> (role='')));
CREATE UNIQUE INDEX IF NOT EXISTS community_rules_key ON community_rules
 (scope,location,role,member,capability) NULLS NOT DISTINCT;
CREATE TABLE IF NOT EXISTS community_follows (
 account uuid REFERENCES community_members ON DELETE CASCADE,
 channel text REFERENCES community_channels ON DELETE CASCADE,PRIMARY KEY(account,channel));
CREATE INDEX IF NOT EXISTS community_author_time ON community_posts(author,created DESC);
INSERT INTO community_channels(slug,category,audience) VALUES
 ('tickets','staff','{moderator}'),('alerts','staff','{moderator}'),
 ('logs','staff','{moderator}'),('moderation','staff','{moderator}') ON CONFLICT DO NOTHING;
INSERT INTO community_channels(slug,category,readonly) VALUES
 ('rules','start',true),('welcome','start',true),('status','start',true),
 ('help','support',false),('ayuda','support',false),('ajuda','support',false),
 ('aide','support',false),('hilfe','support',false),('aiuto','support',false),
 ('ヘルプ','support',false),('도움말','support',false),('pomoc','support',false),
 ('hulp','support',false),('помощь','support',false),('bugs','support',false),('suggestions','support',false),
 ('ps2','platforms',false),('psp','platforms',false),('vita','platforms',false),
 ('ps3','platforms',false),('ps4','platforms',false),('xbox','platforms',false),('xbox-360','platforms',false),
 ('switch','platforms',false),('wii-u','platforms',false),('3ds','platforms',false),
 ('wii','platforms',false),('ds','platforms',false) ON CONFLICT DO NOTHING;
ALTER TABLE community_posts ADD COLUMN IF NOT EXISTS event text NOT NULL DEFAULT '';
CREATE TABLE IF NOT EXISTS community_reminders(
 account uuid REFERENCES community_members ON DELETE CASCADE,
 event text NOT NULL, expires timestamptz NOT NULL,PRIMARY KEY(account,event));
CREATE TABLE IF NOT EXISTS community_announcements(
 key text PRIMARY KEY,revision integer NOT NULL,title text NOT NULL,body text NOT NULL,
 updated timestamptz NOT NULL DEFAULT now());
CREATE TABLE IF NOT EXISTS community_warnings (
 id bigserial PRIMARY KEY,
 account uuid NOT NULL REFERENCES community_members ON DELETE CASCADE,
 actor uuid REFERENCES community_members ON DELETE SET NULL,
 action text NOT NULL DEFAULT 'warn',
 hours integer NOT NULL DEFAULT 0,
 reason text NOT NULL,
 created timestamptz NOT NULL DEFAULT now());
CREATE INDEX IF NOT EXISTS community_warnings_account ON community_warnings(account,created DESC);
`
