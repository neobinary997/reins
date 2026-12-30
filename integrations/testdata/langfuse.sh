#!/usr/bin/env bash
# Run with an empty, private directory. No inherited cloud or application keys.
set -euo pipefail
umask 077
dir=${1:?pass a fresh mktemp -d directory}
port=${2:-13307}
cd "$dir"
[[ "$port" =~ ^[0-9]+$ && ! -e compose.yaml && ! -e .env ]]
curl -fsSL --max-time 45 https://raw.githubusercontent.com/langfuse/langfuse/v4.107.0/docker-compose.yml -o official.yaml
echo 'a1abd7f9985171529fc61e473bbf447dfb49f3cc1c49a8573fca0427d86357ee  official.yaml' | shasum -a 256 -c -
awk -v port="$port" '
  /^    ports:/{skip=1; next}
  skip && /^      /{if ($2=="3000:3000") print "    ports:\n      - 127.0.0.1:" port ":3000";next}
  {skip=0; sub("restart: always","restart: no");print}
' official.yaml > compose.yaml
secret(){ openssl rand -hex 32; }
pg=$(secret)
s3=$(secret)
cat > .env <<ENV
COMPOSE_PROJECT_NAME=reins-$(openssl rand -hex 6)
LANGFUSE_IMAGE_TAG=4.107.0
NEXTAUTH_URL=http://127.0.0.1:$port
NEXTAUTH_SECRET=$(secret)
SALT=$(secret)
ENCRYPTION_KEY=$(secret)
TELEMETRY_ENABLED=false
POSTGRES_PASSWORD=$pg
DATABASE_URL=postgresql://postgres:$pg@postgres:5432/postgres
MINIO_ROOT_PASSWORD=$s3
LANGFUSE_S3_EVENT_UPLOAD_SECRET_ACCESS_KEY=$s3
LANGFUSE_S3_MEDIA_UPLOAD_SECRET_ACCESS_KEY=$s3
LANGFUSE_S3_BATCH_EXPORT_SECRET_ACCESS_KEY=$s3
CLICKHOUSE_PASSWORD=$(secret)
REDIS_AUTH=$(secret)
LANGFUSE_INIT_ORG_ID=reins-org
LANGFUSE_INIT_ORG_NAME=Reins
LANGFUSE_INIT_PROJECT_ID=reins-demo
LANGFUSE_INIT_PROJECT_NAME=Reins
LANGFUSE_INIT_PROJECT_PUBLIC_KEY=pk-lf-$(secret)
LANGFUSE_INIT_PROJECT_SECRET_KEY=sk-lf-$(secret)
LANGFUSE_INIT_USER_EMAIL=demo@reins.example
LANGFUSE_INIT_USER_PASSWORD=Demo1-$(secret)
ENV
cat > client.env <<ENV
export LANGFUSE_BASE_URL=http://127.0.0.1:$port
export LANGFUSE_PROJECT_ID=reins-demo
export LANGFUSE_SECRET_KEY=$(sed -n 's/^LANGFUSE_INIT_PROJECT_SECRET_KEY=//p' .env)
ENV
compose(){ env -i PATH="$PATH" HOME="$HOME" docker compose -f compose.yaml "$@"; }
compose up -d --wait --wait-timeout 180 langfuse-web langfuse-worker
for i in {1..60}; do
  if curl --max-time 2 -fs "http://127.0.0.1:$port/api/public/health"; then exit 0; fi
  sleep 2
done
compose ps
exit 1
