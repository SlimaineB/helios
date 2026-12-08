#!/bin/sh
# One-shot bootstrap for the docker-compose harness.
# 1. waits for the API
# 2. creates the "demo" application (repo served by the git container)
# 3. registers N agents, assigns the app, writes /conf/agent-N.yaml
set -e

env_compat() {
  eval "value=\${HELIOS_$1:-$2}"
  printf '%s' "$value"
}

BASE=$(env_compat SERVER http://server:8080)
NUM_AGENTS="${NUM_AGENTS:-2}"
APP_NAME="demo"
REPO_URL="${DEMO_REPO_URL:-http://repo:8000/demo.git}"
# Optional Basic auth for the operator API (used by the UI-less bootstrap).
OP_USER=$(env_compat OPERATOR_USER "")
OP_PASS=$(env_compat OPERATOR_PASSWORD "")
CURL_AUTH=""
if [ -n "$OP_USER" ]; then
  CURL_AUTH="-u ${OP_USER}:${OP_PASS}"
fi

echo "waiting for API at $BASE ..."
for i in $(seq 1 60); do
  if curl -sf "$BASE/api/v1/health" >/dev/null; then
    break
  fi
  sleep 2
  [ "$i" -eq 60 ] && { echo "API did not become ready" >&2; exit 1; }
done

# Create application; tolerated if it already exists.
app_id=$(curl -sf $CURL_AUTH -X POST "$BASE/api/v1/applications" \
  -H 'Content-Type: application/json' \
  -d "{\"name\":\"$APP_NAME\",\"repo_url\":\"$REPO_URL\",\"branch\":\"main\",\"path\":\"site.yml\",\"autoheal\":true}" \
  | jq -r '.id' 2>/dev/null || true)
if [ "$app_id" = "null" ] || [ -z "$app_id" ]; then
  app_id=$(curl -sf $CURL_AUTH "$BASE/api/v1/applications" | jq -r --arg n "$APP_NAME" '.[] | select(.name==$n) | .id')
fi
echo "application '$APP_NAME' id=$app_id"

# resolve_agent returns the id of an agent by name from the paginated
# /api/v1/agents envelope ({items,total,limit,offset}).
resolve_agent() {
  curl -sf $CURL_AUTH "$BASE/api/v1/agents?limit=500" | jq -r --arg n "$1" 'first(.items[] | select(.name==$n) | .id)'
}

for n in $(seq 1 "$NUM_AGENTS"); do
  agent_name="agent-$n"

  # Prefer the exact agent already configured for this agent (avoids
  # pivoting to a same-named duplicate on re-runs); fall back to the name.
  configured=""
  if [ -f "/conf/agent-$n.yaml" ]; then
    configured=$(sed -n 's/^agent_id: //p' "/conf/agent-$n.yaml")
  fi
  existing=""
  if [ -n "$configured" ]; then
    existing=$(curl -sf $CURL_AUTH "$BASE/api/v1/agents/$configured" | jq -r '.id' 2>/dev/null || true)
  fi
  if [ -z "$existing" ] || [ "$existing" = "null" ]; then
    existing=$(resolve_agent "$agent_name")
  fi

  # Idempotent: reuse the existing agent when present.
  if [ -n "$existing" ] && [ "$existing" != "null" ]; then
    agent_id="$existing"
    echo "reusing existing $agent_name id=$agent_id"
    # Token is only shown at creation: reuse the last written config if present.
    if [ -f "/conf/agent-$n.yaml" ]; then
      token=$(sed -n 's/^token: //p' "/conf/agent-$n.yaml")
    else
      echo "no stored config for $agent_name, skipping token regeneration" >&2
      continue
    fi
  else
    reg=$(curl -sf $CURL_AUTH -X POST "$BASE/api/v1/agents" \
      -H 'Content-Type: application/json' \
      -d "{\"name\":\"$agent_name\"}")
    agent_id=$(echo "$reg" | jq -r '.agent.id')
    token=$(echo "$reg" | jq -r '.token')
    echo "registered $agent_name id=$agent_id"
  fi

  curl -sf $CURL_AUTH -X POST "$BASE/api/v1/agents/$agent_id/assign" \
    -H 'Content-Type: application/json' \
    -d "{\"app_id\":$app_id}" >/dev/null || true

  cat > "/conf/agent-$n.yaml" <<EOF
server: $BASE
token: $token
agent_id: $agent_id
state_dir: /var/lib/helios
poll_interval: 5s
max_concurrent_apps: 4
autoheal: true
EOF
  echo "wrote /conf/agent-$n.yaml"
done

echo "bootstrap complete"