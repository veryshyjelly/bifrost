-- Fresh isolated cluster only. Run with psql -X -v ON_ERROR_STOP=1.
-- The login is deliberately disabled until the administrator sets its password.
CREATE ROLE bifrost_device NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
CREATE DATABASE bifrost_device;
REVOKE ALL ON DATABASE bifrost_device FROM PUBLIC;
GRANT CONNECT ON DATABASE bifrost_device TO bifrost_device;
\connect bifrost_device
REVOKE ALL ON SCHEMA public FROM PUBLIC;
CREATE SCHEMA bifrost_device AUTHORIZATION bifrost_device;
