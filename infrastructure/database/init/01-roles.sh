#!/usr/bin/env bash
# Executado pelo container do Postgres só na primeira inicialização do volume.
# Cria as roles da aplicação com LOGIN e senha. A migração 00001 só as cria
# (NOLOGIN) se ainda não existirem, então este script define as credenciais.
set -euo pipefail

: "${NEXORA_API_DB_PASSWORD:?defina NEXORA_API_DB_PASSWORD}"
: "${NEXORA_ENGINE_DB_PASSWORD:?defina NEXORA_ENGINE_DB_PASSWORD}"

psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" \
  -v api_pw="$NEXORA_API_DB_PASSWORD" -v engine_pw="$NEXORA_ENGINE_DB_PASSWORD" <<'SQL'
CREATE ROLE nexora_api LOGIN NOBYPASSRLS PASSWORD :'api_pw';
CREATE ROLE nexora_engine LOGIN NOBYPASSRLS PASSWORD :'engine_pw';
SQL
