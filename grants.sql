GRANT USAGE ON SCHEMA public TO fq_runtime;
GRANT SELECT ON identities,tenants,objects,events,receipts,versions TO fq_runtime;
GRANT SELECT,INSERT,UPDATE ON stream_heads TO fq_runtime;
GRANT UPDATE(policy) ON tenants TO fq_runtime;
GRANT INSERT ON audit,objects,events,versions,receipts TO fq_runtime;
GRANT UPDATE ON objects,receipts TO fq_runtime;
GRANT SELECT,INSERT,UPDATE ON watches,extracts TO fq_runtime;
GRANT SELECT,INSERT,UPDATE ON subscriptions,manifests,actions TO fq_runtime;
