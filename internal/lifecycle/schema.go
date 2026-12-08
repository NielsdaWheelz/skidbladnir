package lifecycle

const hostMetaSchema = `
CREATE TABLE meta (
 singleton INTEGER PRIMARY KEY CHECK(singleton=1), format INTEGER NOT NULL CHECK(format=4),
 host TEXT NOT NULL, generation TEXT NOT NULL, incarnation TEXT NOT NULL,
 gated INTEGER NOT NULL CHECK(gated IN (0,1)), restore_pending INTEGER NOT NULL DEFAULT 0 CHECK(restore_pending IN (0,1)), view_revision INTEGER NOT NULL DEFAULT 0
) STRICT;`

const hostSchema = hostMetaSchema + `
CREATE TABLE instance (
 id TEXT PRIMARY KEY, runtime_birth TEXT UNIQUE,
 phase TEXT NOT NULL CHECK (phase IN ('reserved','dispatching','active','closing','ended','unresolved','canceled','refused')),
 binding BLOB CHECK(binding IS NULL OR json_valid(CAST(binding AS TEXT))),
 kind TEXT GENERATED ALWAYS AS (json_extract(CAST(binding AS TEXT),'$.kind')),
 server_lifetime TEXT GENERATED ALWAYS AS (json_extract(CAST(binding AS TEXT),'$.value.server')),
 pane_id TEXT GENERATED ALWAYS AS (json_extract(CAST(binding AS TEXT),'$.value.pane')),
 conversation TEXT GENERATED ALWAYS AS (json_extract(CAST(binding AS TEXT),'$.value.conversation')),
 account TEXT GENERATED ALWAYS AS (CASE json_extract(CAST(binding AS TEXT),'$.value.account.kind')
  WHEN 'subscriber' THEN json_extract(CAST(binding AS TEXT),'$.value.account.value.scope')
  WHEN 'ownerHome' THEN json_extract(CAST(binding AS TEXT),'$.value.account.value.homeScope')
 END),
 writer_epoch TEXT GENERATED ALWAYS AS (json_extract(CAST(binding AS TEXT),'$.value.epoch')),
 profile TEXT NOT NULL DEFAULT '', name TEXT NOT NULL DEFAULT '', group_name TEXT NOT NULL DEFAULT '',
 workspace TEXT NOT NULL DEFAULT '', status BLOB, display BLOB, observed_at INTEGER NOT NULL DEFAULT 0,
 family_revision INTEGER NOT NULL DEFAULT 0 CHECK(family_revision>=0), exit_proof TEXT,
 CHECK ((phase NOT IN ('active','closing') OR binding IS NOT NULL) IS TRUE),
 CHECK ((binding IS NULL OR CASE kind
  WHEN 'owned' THEN server_lifetime IS NOT NULL AND pane_id IS NOT NULL AND json_type(CAST(binding AS TEXT),'$.value.generation')='text'
  WHEN 'imported' THEN server_lifetime IS NOT NULL AND pane_id IS NOT NULL AND json_type(CAST(binding AS TEXT),'$.value.birth')='text'
  WHEN 'managed' THEN conversation IS NOT NULL AND account IS NOT NULL AND writer_epoch IS NOT NULL
  ELSE 0 END) IS TRUE)
) STRICT;
CREATE UNIQUE INDEX active_pane ON instance(server_lifetime,pane_id)
    WHERE kind IN ('owned','imported') AND phase IN ('active','closing','unresolved');
CREATE UNIQUE INDEX active_writer ON instance(conversation,account,writer_epoch)
    WHERE kind='managed' AND phase IN ('active','closing','unresolved');
CREATE UNIQUE INDEX active_conversation ON instance(account,conversation)
    WHERE kind='managed' AND phase IN ('active','closing','unresolved');
CREATE INDEX current_instances ON instance(id) WHERE phase IN ('active','closing');
CREATE TRIGGER current_insert AFTER INSERT ON instance WHEN NEW.phase IN ('active','closing')
 BEGIN UPDATE meta SET view_revision=view_revision+1; END;
CREATE TRIGGER current_update AFTER UPDATE OF phase,binding,name,group_name,workspace,status,display,observed_at ON instance
 WHEN OLD.phase IN ('active','closing') OR NEW.phase IN ('active','closing')
 BEGIN UPDATE meta SET view_revision=view_revision+1; END;
CREATE TABLE writer_claim (
 provider TEXT NOT NULL, account TEXT NOT NULL, native_thread TEXT,
 conversation TEXT NOT NULL, instance TEXT NOT NULL UNIQUE REFERENCES instance(id),
 PRIMARY KEY (provider,account,conversation)
) STRICT;
CREATE UNIQUE INDEX native_writer ON writer_claim(provider,account,native_thread) WHERE native_thread IS NOT NULL;
CREATE TABLE operation (
 incarnation TEXT NOT NULL, id TEXT NOT NULL, owner TEXT NOT NULL, kind TEXT NOT NULL CHECK(kind IN ('launch','close')),
 request BLOB NOT NULL, fingerprint BLOB NOT NULL,
 phase TEXT NOT NULL CHECK (
  (kind='launch' AND phase IN ('reserved','dispatching','opened','canceled','refused','partial','ended','unresolved')) OR
  (kind='close' AND phase IN ('needs_confirmation','closing','closed','refused','partial','unresolved'))
 ),
 revision INTEGER NOT NULL DEFAULT 0 CHECK(revision>=0),
 instance TEXT REFERENCES instance(id), receipt BLOB, permit BLOB, executor TEXT,
 PRIMARY KEY (incarnation,id)
) STRICT;
`
