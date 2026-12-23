-- Run only against the detached recovery copy, as a migration operator.
-- No live worker should point to this database until reconciliation is complete.
BEGIN;
UPDATE identities SET revoked=true;
UPDATE tenants SET policy=policy+1;
UPDATE watches SET expires=now(),generation=generation+1,lease_id='';
UPDATE extracts SET expires=now(),generation=generation+1,state='failed' WHERE state='leased';
DELETE FROM approvals;
DELETE FROM cursors;
DELETE FROM subscriptions;
DELETE FROM jobs;
COMMIT;
