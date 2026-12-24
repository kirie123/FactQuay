-- Run periodically as the database operator. Each invocation does bounded work.
DELETE FROM approvals WHERE ctid IN (SELECT ctid FROM approvals WHERE expires<now() LIMIT 1000);
DELETE FROM cursors WHERE ctid IN (SELECT ctid FROM cursors WHERE expires<now() LIMIT 1000);
DELETE FROM receipts WHERE ctid IN (SELECT ctid FROM receipts WHERE created<now()-interval '7 days' LIMIT 1000);
DELETE FROM manifests WHERE ctid IN (
 SELECT m.ctid FROM manifests m JOIN subscriptions s
 ON (m.tenant,m.domain,m.subscription)=(s.tenant,s.domain,s.id)
 WHERE s.created<now()-interval '15 minutes' LIMIT 10000);
DELETE FROM jobs WHERE ctid IN (SELECT ctid FROM jobs WHERE expires<now() LIMIT 5);
DELETE FROM subscriptions WHERE ctid IN (SELECT ctid FROM subscriptions WHERE NOT snapshot_ready AND created<now()-interval '15 minutes' LIMIT 5);
