\getenv app_password POSTGRES_PASSWORD
CREATE ROLE development_plan LOGIN PASSWORD :'app_password';
GRANT CONNECT ON DATABASE development_plan TO development_plan;
GRANT USAGE ON SCHEMA public TO development_plan;
