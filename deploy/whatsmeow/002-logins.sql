-- Fresh dedicated cluster only, after provision.sql. Keep secrets out of argv.
\getenv bridge_password NATIVE_BRIDGE_PASSWORD
\getenv device_password NATIVE_DEVICE_PASSWORD
CREATE ROLE bifrost LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION PASSWORD :'bridge_password';
CREATE DATABASE bifrost OWNER bifrost;
REVOKE ALL ON DATABASE bifrost FROM PUBLIC;
ALTER ROLE bifrost_device LOGIN PASSWORD :'device_password';
