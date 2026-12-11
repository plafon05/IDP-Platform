\getenv app_password POSTGRES_PASSWORD
CREATE ROLE employee LOGIN PASSWORD :'app_password';
GRANT CONNECT ON DATABASE employee TO employee;
GRANT USAGE ON SCHEMA public TO employee;
