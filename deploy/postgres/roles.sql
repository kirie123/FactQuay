\getenv app_password FQ_DB_APP
SELECT 'CREATE ROLE fq_runtime LOGIN' WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname='fq_runtime') \gexec
ALTER ROLE fq_runtime LOGIN NOSUPERUSER NOBYPASSRLS PASSWORD :'app_password';
