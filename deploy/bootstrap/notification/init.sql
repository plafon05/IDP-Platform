\getenv app_password POSTGRES_PASSWORD
CREATE ROLE notification LOGIN PASSWORD :'app_password';
GRANT CONNECT ON DATABASE notification TO notification;
GRANT USAGE ON SCHEMA public TO notification;
