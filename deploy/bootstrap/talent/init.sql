\getenv app_password POSTGRES_PASSWORD
CREATE ROLE talent LOGIN PASSWORD :'app_password';
GRANT CONNECT ON DATABASE talent TO talent;
GRANT USAGE ON SCHEMA public TO talent;
