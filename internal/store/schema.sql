CREATE TABLE IF NOT EXISTS scheduled_runs(job_id TEXT NOT NULL,due TEXT NOT NULL,revision TEXT NOT NULL,scope TEXT NOT NULL,state TEXT NOT NULL,PRIMARY KEY(job_id,due));
CREATE TABLE IF NOT EXISTS bindings(
  scope TEXT NOT NULL, job INTEGER NOT NULL, native TEXT NOT NULL UNIQUE,
  opened INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(scope,job));
CREATE TABLE IF NOT EXISTS native_account(
 native TEXT PRIMARY KEY REFERENCES bindings(native) ON DELETE CASCADE,
 slot TEXT NOT NULL, identity_hash TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS turn_account(
 seq INTEGER PRIMARY KEY REFERENCES inbox(seq),slot TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS new_assignments(seq INTEGER PRIMARY KEY REFERENCES turn_account(seq),slot TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS supplied(
 native TEXT NOT NULL REFERENCES bindings(native) ON DELETE CASCADE,
 name TEXT NOT NULL, digest TEXT NOT NULL, PRIMARY KEY(native,name));
CREATE TABLE IF NOT EXISTS inbox(
  seq INTEGER PRIMARY KEY,bot TEXT NOT NULL,uid INTEGER NOT NULL,scope TEXT NOT NULL,
  session TEXT NOT NULL DEFAULT '',
  job INTEGER NOT NULL DEFAULT 0,cmd TEXT NOT NULL,body TEXT NOT NULL,src INTEGER NOT NULL,
  state TEXT NOT NULL,created INTEGER NOT NULL DEFAULT(unixepoch()),UNIQUE(bot,uid));
CREATE TABLE IF NOT EXISTS note_versions(seq INTEGER PRIMARY KEY REFERENCES inbox(seq), digest BLOB NOT NULL CHECK(length(digest)=32), parent INTEGER REFERENCES note_versions(seq));
CREATE INDEX IF NOT EXISTS pending ON inbox(state,seq);
CREATE INDEX IF NOT EXISTS inbox_created ON inbox(created);
CREATE INDEX IF NOT EXISTS inbox_session ON inbox(session,seq);
CREATE UNIQUE INDEX IF NOT EXISTS serial ON inbox(session,job) WHERE state='running';
CREATE TABLE IF NOT EXISTS outbox(
  seq INTEGER PRIMARY KEY REFERENCES inbox(seq),body TEXT NOT NULL,state TEXT NOT NULL DEFAULT 'pending',sent_id INTEGER);
CREATE TABLE IF NOT EXISTS job_clock(seq INTEGER PRIMARY KEY REFERENCES inbox(seq), started INTEGER NOT NULL DEFAULT(unixepoch()), due INTEGER NOT NULL DEFAULT(unixepoch()+60));
CREATE TABLE IF NOT EXISTS progress(id INTEGER PRIMARY KEY,seq INTEGER NOT NULL REFERENCES inbox(seq),state TEXT NOT NULL,sent_id INTEGER);
CREATE INDEX IF NOT EXISTS active_clock ON job_clock(due);
CREATE TRIGGER IF NOT EXISTS clock_start AFTER UPDATE OF state ON inbox WHEN (NEW.job>0 OR NEW.cmd='/job') AND NEW.state='running' AND OLD.state='queued' BEGIN
 INSERT INTO job_clock(seq) VALUES(NEW.seq); END;
CREATE TRIGGER IF NOT EXISTS clock_stop AFTER UPDATE OF state ON inbox WHEN OLD.state='running' AND NEW.state<>'running' BEGIN
 DELETE FROM job_clock WHERE seq=NEW.seq; END;
CREATE TABLE IF NOT EXISTS turn_order(seq INTEGER PRIMARY KEY REFERENCES inbox(seq), ord INTEGER NOT NULL UNIQUE);
CREATE INDEX IF NOT EXISTS turn_order_ord ON turn_order(ord);
CREATE TABLE IF NOT EXISTS receipts(scope TEXT NOT NULL,job INTEGER NOT NULL,summary TEXT NOT NULL,PRIMARY KEY(scope,job));
CREATE TABLE IF NOT EXISTS usage(seq INTEGER PRIMARY KEY REFERENCES inbox(seq),stats TEXT NOT NULL);
-- Numeric observations only. Retain them across /new, like usage itself.
CREATE TABLE IF NOT EXISTS turn_metrics(
 seq INTEGER PRIMARY KEY REFERENCES inbox(seq) ON DELETE CASCADE,
 mode TEXT NOT NULL, tools INTEGER NOT NULL, elapsed_ms INTEGER NOT NULL,
 corrected INTEGER NOT NULL DEFAULT 0);
-- Lower bounds on interrupted Codex calls, never mixed with completed usage.
CREATE TABLE IF NOT EXISTS partial_usage(seq INTEGER PRIMARY KEY REFERENCES inbox(seq),
 fresh INTEGER NOT NULL,cached INTEGER NOT NULL,generated INTEGER NOT NULL);
-- Presentation metadata stays outside the text used for context and handoffs.
CREATE TABLE IF NOT EXISTS answer_models(seq INTEGER PRIMARY KEY REFERENCES inbox(seq) ON DELETE CASCADE,label TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS answer_details(seq INTEGER PRIMARY KEY REFERENCES answer_models(seq) ON DELETE CASCADE,
 effort TEXT NOT NULL, used INTEGER NOT NULL, capacity INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS research_queue(uid INTEGER PRIMARY KEY,payload TEXT);
CREATE TABLE IF NOT EXISTS attachment(seq INTEGER PRIMARY KEY REFERENCES inbox(seq),file_id TEXT NOT NULL,kind TEXT NOT NULL);
-- Per-conversation choices are ordered against inbox sequence numbers. A job
-- always uses the selection in effect at the time its first request arrived.
CREATE TABLE IF NOT EXISTS route_changes(seq INTEGER PRIMARY KEY REFERENCES inbox(seq),scope TEXT NOT NULL,backend TEXT NOT NULL CHECK(backend IN ('claude','codex','anthropic-api','agy')),model TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS scope_routes ON route_changes(scope,seq);
CREATE TABLE IF NOT EXISTS codex_threads(native TEXT PRIMARY KEY REFERENCES bindings(native) ON DELETE CASCADE,thread TEXT NOT NULL UNIQUE,identity_hash TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS agy_conversations(native TEXT PRIMARY KEY REFERENCES bindings(native) ON DELETE CASCADE,conversation TEXT NOT NULL UNIQUE,identity_hash TEXT NOT NULL,prompt_hash TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS confirmed_turns(seq INTEGER PRIMARY KEY REFERENCES inbox(seq),native TEXT NOT NULL REFERENCES bindings(native) ON DELETE CASCADE,backend TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS confirmed_backend ON confirmed_turns(native,backend,seq);
-- One model call, not a sum over all tool calls. No prompt or message text.
CREATE TABLE IF NOT EXISTS context_samples(
 seq INTEGER PRIMARY KEY REFERENCES inbox(seq), last_input INTEGER NOT NULL,
 completed INTEGER NOT NULL DEFAULT(unixepoch()), compacted INTEGER NOT NULL);
-- Physical transcripts can change without changing the Telegram conversation,
-- other logins, the default route, or numbered jobs.
CREATE TABLE IF NOT EXISTS context_segments(
 seq INTEGER PRIMARY KEY REFERENCES inbox(seq), native TEXT NOT NULL REFERENCES bindings(native) ON DELETE CASCADE,
 backend TEXT NOT NULL, session TEXT NOT NULL, previous TEXT NOT NULL,
 previous_input INTEGER NOT NULL, idle INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS latest_segment ON context_segments(native,backend,seq);
CREATE TABLE IF NOT EXISTS chat_flags(
 seq INTEGER PRIMARY KEY REFERENCES inbox(seq), ready_ms INTEGER NOT NULL DEFAULT 0);
-- Link the additional user messages actually included in a merged prompt.
CREATE TABLE IF NOT EXISTS chat_merges(
 parent INTEGER NOT NULL REFERENCES inbox(seq),seq INTEGER PRIMARY KEY REFERENCES inbox(seq), CHECK(seq>parent));
CREATE INDEX IF NOT EXISTS merged_parent ON chat_merges(parent,seq);
CREATE TABLE IF NOT EXISTS input_proof(
 native TEXT NOT NULL,name TEXT NOT NULL,proof BLOB NOT NULL CHECK(length(proof)=32),
 PRIMARY KEY(native,name),FOREIGN KEY(native,name) REFERENCES supplied(native,name) ON DELETE CASCADE);

-- Observed forum speech is reference data only. No row here enters the job queue.
CREATE TABLE IF NOT EXISTS topic_lines(
 chat INTEGER NOT NULL,thread INTEGER NOT NULL,mid INTEGER NOT NULL,stamp INTEGER NOT NULL,
 speaker TEXT NOT NULL,body TEXT NOT NULL,reply INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY(chat,thread,mid)) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS topic_expiry ON topic_lines(stamp);
-- File references shared in a research room, so a later tag can reattach them.
CREATE TABLE IF NOT EXISTS topic_media(
 chat INTEGER NOT NULL,thread INTEGER NOT NULL,mid INTEGER NOT NULL,stamp INTEGER NOT NULL,
 uid INTEGER NOT NULL,file_id TEXT NOT NULL,kind TEXT NOT NULL,name TEXT NOT NULL DEFAULT '',
 PRIMARY KEY(chat,thread,mid)) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS topic_media_expiry ON topic_media(stamp);

-- Small, content-free observations. The scope and delivery state live on the original turn.
CREATE TABLE IF NOT EXISTS plan_samples(
 seq INTEGER PRIMARY KEY REFERENCES inbox(seq) ON DELETE CASCADE,
 backend TEXT NOT NULL, model TEXT NOT NULL, resumed INTEGER NOT NULL,
 kind TEXT NOT NULL, focused INTEGER NOT NULL, fresh INTEGER NOT NULL,
 cached INTEGER NOT NULL, generated INTEGER NOT NULL, elapsed_ms INTEGER NOT NULL,
 tools INTEGER NOT NULL, corrected INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS plan_recent ON plan_samples(backend,model,resumed,kind,seq);
CREATE TABLE IF NOT EXISTS alternate_account(
 native TEXT PRIMARY KEY REFERENCES bindings(native) ON DELETE CASCADE,
 slot TEXT NOT NULL, identity_hash TEXT NOT NULL);
-- A separate systemd user unit runs the command. The inbox row becomes a
-- normal job only once a result is known. Never replay a command on recovery.
CREATE TABLE IF NOT EXISTS background(
 seq INTEGER PRIMARY KEY REFERENCES inbox(seq),parent INTEGER NOT NULL REFERENCES inbox(seq),
 anchor INTEGER NOT NULL, token TEXT UNIQUE NOT NULL, started INTEGER, result INTEGER, closed INTEGER);
CREATE INDEX IF NOT EXISTS background_open ON background(seq) WHERE closed IS NULL;
CREATE TABLE IF NOT EXISTS background_meta(
 seq INTEGER PRIMARY KEY REFERENCES background(seq), signature TEXT NOT NULL, title TEXT NOT NULL,
 estimate INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS background_signature ON background_meta(signature);
CREATE TABLE IF NOT EXISTS background_seen(
 native TEXT NOT NULL REFERENCES bindings(native) ON DELETE CASCADE,
 backend TEXT NOT NULL, session TEXT NOT NULL, seq INTEGER NOT NULL REFERENCES background(seq),
 PRIMARY KEY(native,backend,session,seq));
CREATE TABLE IF NOT EXISTS outgoing(seq INTEGER PRIMARY KEY REFERENCES inbox(seq),folder TEXT NOT NULL UNIQUE);

-- Resolve a floating selector once per request or job, including its follow-ups.
CREATE TABLE IF NOT EXISTS resolved_models(seq INTEGER PRIMARY KEY REFERENCES inbox(seq), model TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS route_options(seq INTEGER PRIMARY KEY REFERENCES inbox(seq), effort TEXT NOT NULL, inherit INTEGER NOT NULL, default_for TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS default_routes ON route_options(default_for,seq) WHERE default_for<>'';
CREATE INDEX IF NOT EXISTS scoped_history ON inbox(scope,seq);
-- Scoped skill supplements are never written into another sender's system prompt.
CREATE TABLE IF NOT EXISTS lessons(
 id INTEGER PRIMARY KEY AUTOINCREMENT, scope TEXT NOT NULL, kind TEXT NOT NULL, topic TEXT NOT NULL,
 skill TEXT NOT NULL, keywords TEXT NOT NULL, body TEXT NOT NULL, source INTEGER NOT NULL REFERENCES inbox(seq),
 revisions INTEGER NOT NULL DEFAULT 1, UNIQUE(scope,kind,topic));
CREATE INDEX IF NOT EXISTS scope_lessons ON lessons(scope,source DESC);

-- Optional local loop. Existing and in-flight one-shot jobs need no migration.
CREATE TABLE IF NOT EXISTS background_policy(
 seq INTEGER PRIMARY KEY REFERENCES background(seq),
 mode TEXT NOT NULL CHECK(mode IN ('steps','until')),
 attempts INTEGER NOT NULL CHECK(attempts>0),
 delay INTEGER NOT NULL CHECK(delay>=0),
 notify INTEGER NOT NULL CHECK(notify IN (0,1)),
 step INTEGER NOT NULL DEFAULT 0);
