\getenv app_password APP_PASSWORD
CREATE ROLE analytics LOGIN PASSWORD :'app_password';
GRANT CONNECT ON DATABASE analytics TO analytics;
GRANT USAGE ON SCHEMA public TO analytics;
