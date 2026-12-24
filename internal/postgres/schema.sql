-- Apply with the deployment account in a dedicated database.
BEGIN;
CREATE TABLE IF NOT EXISTS tenants (
 id text PRIMARY KEY, policy bigint NOT NULL DEFAULT 1,
 head bigint NOT NULL DEFAULT 0, personal boolean NOT NULL DEFAULT false
);
ALTER TABLE tenants ADD COLUMN IF NOT EXISTS external_crm boolean NOT NULL DEFAULT false;
CREATE TABLE IF NOT EXISTS stream_heads(id text PRIMARY KEY REFERENCES tenants, head bigint NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS identities (
 digest bytea PRIMARY KEY, tenant text NOT NULL REFERENCES tenants,
 actor text NOT NULL, domain text NOT NULL, kind text NOT NULL,
 expires timestamptz NOT NULL, revoked boolean NOT NULL DEFAULT false,
 UNIQUE(tenant,domain,actor)
);
ALTER TABLE identities ADD COLUMN IF NOT EXISTS sponsor text;
ALTER TABLE identities ADD COLUMN IF NOT EXISTS purpose text NOT NULL DEFAULT '';
CREATE OR REPLACE VIEW effective_members AS
 SELECT i.* FROM identities i
 WHERE NOT i.revoked AND i.expires>clock_timestamp() AND
 (i.sponsor IS NULL OR EXISTS(
 SELECT FROM identities p WHERE p.tenant=i.tenant AND p.domain=i.domain AND p.actor=i.sponsor
 AND NOT p.revoked AND p.expires>clock_timestamp() AND p.sponsor IS NULL AND p.kind IN ('sales','manager')
 ));
CREATE TABLE IF NOT EXISTS objects (
 tenant text NOT NULL, domain text NOT NULL, id text NOT NULL,
 collection text NOT NULL, revision bigint NOT NULL DEFAULT 1,
 owner text NOT NULL DEFAULT '', state text NOT NULL DEFAULT 'open',
 data jsonb NOT NULL CHECK(jsonb_typeof(data)='object'),
 updated timestamptz NOT NULL DEFAULT clock_timestamp(),
 PRIMARY KEY(tenant,domain,id)
);
CREATE UNIQUE INDEX IF NOT EXISTS project_keys ON objects(tenant,domain,collection,(data->>'project')) WHERE collection IN ('candidates','opportunities');
CREATE UNIQUE INDEX IF NOT EXISTS template_keys ON objects(tenant,domain,collection,(data->>'business_key')) WHERE data ? 'business_key';
CREATE UNIQUE INDEX IF NOT EXISTS registered_company ON objects(tenant,domain,(data->>'jurisdiction'),(data->>'registration')) WHERE collection='companies';
CREATE UNIQUE INDEX IF NOT EXISTS payment_reference ON objects(tenant,domain,(data->>'payment_ref')) WHERE collection='payments';
CREATE UNIQUE INDEX IF NOT EXISTS active_participant ON objects(tenant,domain,(data->>'parent'),(data->>'contact_id'),(data->>'role')) WHERE collection='participants' AND state='open';
CREATE UNIQUE INDEX IF NOT EXISTS activity_source ON objects(tenant,domain,(data->>'parent'),(data->>'source_ref')) WHERE collection='activities' AND data ? 'source_ref';
CREATE INDEX IF NOT EXISTS company_edges ON objects(tenant,domain,(data->>'company_id'),id);
CREATE INDEX IF NOT EXISTS contact_edges ON objects(tenant,domain,(data->>'contact_id'),id);
CREATE INDEX IF NOT EXISTS deal_stage ON objects(tenant,domain,(data->>'stage'),id) WHERE collection='opportunities';
CREATE INDEX IF NOT EXISTS collection_page ON objects(tenant,domain,collection,id);
CREATE INDEX IF NOT EXISTS open_queue ON objects(tenant,domain,id) WHERE state='pending_review';
CREATE INDEX IF NOT EXISTS unassigned ON objects(tenant,domain,id) WHERE state='open' AND owner='' AND collection='candidates';
CREATE INDEX IF NOT EXISTS parent_edges ON objects(tenant,domain,(data->>'parent'),id);
CREATE INDEX IF NOT EXISTS listing ON objects(tenant,domain,collection,updated,id);
CREATE INDEX IF NOT EXISTS assignments ON objects(tenant,domain,collection,owner,state,id);
CREATE TABLE IF NOT EXISTS versions (
 tenant text NOT NULL, domain text NOT NULL, id text NOT NULL, revision bigint NOT NULL,
 body jsonb NOT NULL, PRIMARY KEY(tenant,domain,id,revision),
 FOREIGN KEY(tenant,domain,id) REFERENCES objects
);
CREATE TABLE IF NOT EXISTS events (
 tenant text NOT NULL, domain text NOT NULL, pos bigint NOT NULL, event_id uuid NOT NULL DEFAULT gen_random_uuid(),
 id text NOT NULL, revision bigint NOT NULL, kind text NOT NULL, created timestamptz DEFAULT now(),
 PRIMARY KEY(tenant,pos), FOREIGN KEY(tenant,domain,id,revision) REFERENCES versions
);
CREATE TABLE IF NOT EXISTS receipts (
 tenant text NOT NULL, domain text NOT NULL, actor text NOT NULL, op text NOT NULL,
 key text NOT NULL, digest bytea NOT NULL, id uuid NOT NULL DEFAULT gen_random_uuid(),
 response jsonb, status int, created timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(tenant,domain,actor,op,key), UNIQUE(tenant,domain,id)
);
CREATE TABLE IF NOT EXISTS audit (
 tenant text NOT NULL, domain text NOT NULL, actor text NOT NULL, op text NOT NULL,
 request_id text NOT NULL, status int NOT NULL, created timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX IF NOT EXISTS audit_recent ON audit(tenant,domain,created DESC);
CREATE TABLE IF NOT EXISTS watches(
 tenant text NOT NULL,domain text NOT NULL,id text NOT NULL,
 collector text NOT NULL, generation int NOT NULL DEFAULT 0, lease_id text NOT NULL DEFAULT '',
 expires timestamptz NOT NULL DEFAULT '-infinity', checkpoint int NOT NULL DEFAULT 0,
 cursor_value text NOT NULL DEFAULT '', last_ok timestamptz, remaining int NOT NULL DEFAULT 10000,
 PRIMARY KEY(tenant,domain,id)
);
CREATE TABLE IF NOT EXISTS extracts(
 tenant text NOT NULL,domain text NOT NULL,id text NOT NULL,watch_id text NOT NULL,
 external_id text NOT NULL,version int NOT NULL,excerpt text NOT NULL,
 state text NOT NULL DEFAULT 'ready', actor text, generation int NOT NULL DEFAULT 0,
 expires timestamptz NOT NULL DEFAULT '-infinity', observation text, created timestamptz DEFAULT now(),
 PRIMARY KEY(tenant,domain,id), UNIQUE(tenant,domain,watch_id,external_id,version),
 FOREIGN KEY(tenant,domain,watch_id) REFERENCES watches
);
CREATE INDEX IF NOT EXISTS extract_reference ON extracts(tenant,domain,observation) WHERE observation IS NOT NULL;
CREATE INDEX IF NOT EXISTS extraction_queue ON extracts(tenant,domain,watch_id,created,id) WHERE state IN ('ready','leased');
CREATE INDEX IF NOT EXISTS ready_work ON extracts(tenant,domain,watch_id,state,created);
CREATE TABLE IF NOT EXISTS subscriptions(
 tenant text NOT NULL,domain text NOT NULL,id text NOT NULL,
 actor text NOT NULL, collection text NOT NULL, position bigint NOT NULL, policy bigint NOT NULL,
 page_token text, page_end bigint, previous_token text, snapshot_cursor text NOT NULL DEFAULT '',
 snapshot_ready boolean NOT NULL DEFAULT false, created timestamptz DEFAULT clock_timestamp(),
 PRIMARY KEY(tenant,domain,id)
);
CREATE TABLE IF NOT EXISTS manifests(
 tenant text NOT NULL, domain text NOT NULL,subscription text NOT NULL,id text NOT NULL, revision bigint NOT NULL,
 PRIMARY KEY(tenant,domain,subscription,id),
 FOREIGN KEY(tenant,domain,subscription) REFERENCES subscriptions ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS actions(
 tenant text NOT NULL,domain text NOT NULL,id text NOT NULL,actor text NOT NULL,result jsonb NOT NULL,
 PRIMARY KEY(tenant,domain,actor,id)
);
CREATE TABLE IF NOT EXISTS jobs(
 tenant text NOT NULL, domain text NOT NULL, id text NOT NULL, actor text NOT NULL,
 kind text NOT NULL, state text NOT NULL, policy bigint NOT NULL, collection text NOT NULL,
 created timestamptz NOT NULL DEFAULT now(), expires timestamptz NOT NULL DEFAULT now()+interval '24 hours',
 PRIMARY KEY(tenant,domain,id)
);
CREATE TABLE IF NOT EXISTS chunks(
 tenant text NOT NULL,domain text NOT NULL,job text NOT NULL,part int NOT NULL,
 payload jsonb NOT NULL,
 PRIMARY KEY(tenant,domain,job,part),FOREIGN KEY(tenant,domain,job) REFERENCES jobs ON DELETE CASCADE
);
ALTER TABLE jobs ADD COLUMN IF NOT EXISTS total_bytes bigint;
ALTER TABLE jobs ADD COLUMN IF NOT EXISTS total_parts int;
ALTER TABLE jobs ADD COLUMN IF NOT EXISTS total_rows int;
UPDATE jobs j SET (total_bytes,total_parts,total_rows)=(SELECT coalesce(sum(octet_length(payload::text)),0),count(*),coalesce(sum(jsonb_array_length(payload)),0) FROM chunks c WHERE c.job=j.id AND c.tenant=j.tenant AND c.domain=j.domain) WHERE total_parts IS NULL;
CREATE INDEX IF NOT EXISTS observation_source ON objects(tenant,domain,(data->>'source_version_id')) WHERE collection='observations';
CREATE TABLE IF NOT EXISTS job_manifest (
tenant text NOT NULL, domain text NOT NULL, subscription text NOT NULL, id text NOT NULL, revision bigint NOT NULL,
PRIMARY KEY(tenant,domain,subscription,id), FOREIGN KEY(tenant,domain,subscription) REFERENCES jobs ON DELETE CASCADE);
CREATE TABLE IF NOT EXISTS approvals(
 tenant text NOT NULL,domain text NOT NULL,actor text NOT NULL,proposal text NOT NULL,
 revision int NOT NULL,decision text NOT NULL,policy bigint NOT NULL,token bytea NOT NULL,
 expires timestamptz NOT NULL, PRIMARY KEY(tenant,domain,actor,token));
CREATE TABLE IF NOT EXISTS cursors(
tenant text NOT NULL,domain text NOT NULL,actor text NOT NULL,id text NOT NULL,query_hash bytea NOT NULL,
after_id text NOT NULL,policy bigint NOT NULL,expires timestamptz NOT NULL, PRIMARY KEY(tenant,domain,id));
CREATE INDEX IF NOT EXISTS cursors_expiry ON cursors(expires);
DO $$
DECLARE tab text;
BEGIN
 FOREACH tab IN ARRAY ARRAY['cursors','approvals','job_manifest','jobs','chunks','subscriptions','manifests','actions','watches','extracts','objects','versions','events','receipts','audit'] LOOP
 EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY',tab);
 EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY',tab);
 EXECUTE format('DROP POLICY IF EXISTS scope ON %I',tab);
 EXECUTE format('CREATE POLICY scope ON %I USING (tenant=current_setting(''fq.tenant'',true) AND domain=current_setting(''fq.domain'',true))',tab);
 END LOOP;
END $$;
COMMIT;
