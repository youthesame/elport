#!/bin/sh
# Ephemeral HTTPS eLabFTW 6.0.9 + MySQL 8.4 for the elport live contract suite.
# Apple `container` on macOS, else `docker compose` with docker-compose.test.yml. Published on 127.0.0.1 only.
#   elab-container.sh up | down | exec <cmd...> | run <cmd...>
#   run = up, then <cmd> with ELPORT_CONTRACT_URL / ELPORT_CONTRACT_OWNER_KEY / ELPORT_CONTRACT_PEER_KEY /
#   SSL_CERT_FILE exported, and always down on exit.
#   exec = run <cmd> with the same environment against an already-started container (no teardown).
set -eu
HERE=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=/dev/null
. "$HERE/images.env"
NAME=elport-contract
PORT=${ELAB_PORT:-3149}
if command -v container >/dev/null 2>&1; then
  RT=container
  TLS_BASE="${TMPDIR:-/tmp}"
elif command -v docker >/dev/null 2>&1; then
  RT=compose
  TLS_BASE=/tmp
else
  echo "elab-container.sh needs Apple \`container\` or Docker (\`docker compose\`)" >&2
  exit 1
fi

TLS_DIR="${TLS_BASE%/}/elport-contract-tls-$PORT"
ELPORT_CONTRACT_URL="https://127.0.0.1:$PORT"
ELPORT_CONTRACT_OWNER_KEY=$ELAB_OWNER_KEY
ELPORT_CONTRACT_PEER_KEY=$ELAB_PEER_KEY
SSL_CERT_FILE="$TLS_DIR/cert.pem"
ELAB_TLS_DIR=$TLS_DIR
export ELPORT_CONTRACT_URL ELPORT_CONTRACT_OWNER_KEY ELPORT_CONTRACT_PEER_KEY SSL_CERT_FILE
export ELAB_PORT="$PORT" ELAB_TLS_DIR ELAB_IMAGE MYSQL_IMAGE ELAB_SECRET_KEY

wait_for() { # <seconds> <cmd...>
  n=$1
  shift
  until "$@" >/dev/null 2>&1; do
    n=$((n - 1))
    [ "$n" -gt 0 ] || {
      echo "timeout: $*" >&2
      return 1
    }
    sleep 1
  done
}

make_tls() {
  rm -rf "$TLS_DIR"
  mkdir -m 0755 "$TLS_DIR"
  openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 1 \
    -subj "/CN=127.0.0.1" -addext "subjectAltName=IP:127.0.0.1" \
    -keyout "$TLS_DIR/key.pem" -out "$TLS_DIR/cert.pem" >/dev/null 2>&1
  chmod 0644 "$TLS_DIR/cert.pem" "$TLS_DIR/key.pem"
}

db_ip() {
  if command -v jq >/dev/null 2>&1; then
    container inspect "$NAME-db" | jq -r '.[0].status.networks[0].ipv4Address' | cut -d/ -f1
  else
    container inspect "$NAME-db" | tr -d '\n' |
      sed -n 's/.*"ipv4Address"[[:space:]]*:[[:space:]]*"\([0-9.]*\)[/"].*/\1/p'
  fi
}

container_down() {
  container stop "$NAME-web" "$NAME-db" >/dev/null 2>&1 || true
  container delete --force "$NAME-web" "$NAME-db" >/dev/null 2>&1 || true
  container network delete "$NAME-net" >/dev/null 2>&1 || true
}

container_up() {
  container network create "$NAME-net" >/dev/null
  container run -d --progress none --name "$NAME-db" --network "$NAME-net" \
    -e MYSQL_ROOT_PASSWORD=contract-root -e MYSQL_DATABASE=elabftw \
    -e MYSQL_USER=elabftw -e MYSQL_PASSWORD=contract-db \
    "$MYSQL_IMAGE" >/dev/null
  DB_IP=$(db_ip)
  [ -n "$DB_IP" ] || {
    echo "could not read the IPv4 address of $NAME-db" >&2
    return 1
  }
  wait_for 180 container exec "$NAME-db" mysqladmin ping -h127.0.0.1 -uelabftw -pcontract-db --silent
  container run -d --progress none --name "$NAME-web" --network "$NAME-net" -p "127.0.0.1:$PORT:8080" \
    --user 1000:1000 --tmpfs /run --tmpfs /var/cache/elabftw \
    --tmpfs /var/lib/elabftw/uploads --tmpfs /var/lib/elabftw/exports \
    -v "$TLS_DIR:/tls:ro" \
    -e DB_HOST="$DB_IP" -e DB_NAME=elabftw -e DB_USER=elabftw -e DB_PASSWORD=contract-db \
    -e SECRET_KEY="$ELAB_SECRET_KEY" -e SITE_URL="$ELPORT_CONTRACT_URL" \
    -e TLS_CERT_PATH=/tls/cert.pem -e TLS_KEY_PATH=/tls/key.pem \
    -e PHP_TIMEZONE=UTC -e TZ=UTC \
    "$ELAB_IMAGE" >/dev/null
  wait_for 180 container exec "$NAME-web" sh /etc/nginx/healthcheck.sh
  container exec -i "$NAME-web" sh -c 'cat > /var/cache/elabftw/php/seed.yml' <"$HERE/seed.yml"
  container exec "$NAME-web" /elabftw/bin/init db:populate /var/cache/elabftw/php/seed.yml -y --fast >/dev/null
}

compose() { docker compose --env-file "$HERE/images.env" -f "$HERE/docker-compose.test.yml" "$@"; }
compose_down() { compose down -v >/dev/null 2>&1 || true; }
compose_up() {
  compose up -d --wait --quiet-pull
  compose exec -T web sh -c 'cat > /var/cache/elabftw/php/seed.yml' <"$HERE/seed.yml"
  compose exec -T web /elabftw/bin/init db:populate /var/cache/elabftw/php/seed.yml -y --fast >/dev/null
}

down() {
  "${RT}_down"
  rm -rf "$TLS_DIR"
}

up() {
  down
  make_tls
  "${RT}_up"
  wait_for 60 curl --cacert "$TLS_DIR/cert.pem" -fsS -H "Authorization: $ELAB_OWNER_KEY" \
    "$ELPORT_CONTRACT_URL/api/v2/users/me"
  echo "eLabFTW 6.0.9 ready at $ELPORT_CONTRACT_URL (CA: $SSL_CERT_FILE)"
}

case "${1:-}" in
up) up ;;
down) down ;;
exec)
  shift
  [ "$#" -gt 0 ] || {
    echo "usage: $0 exec <cmd...>" >&2
    exit 2
  }
  exec "$@"
  ;;
run)
  shift
  [ "$#" -gt 0 ] || {
    echo "usage: $0 run <cmd...>" >&2
    exit 2
  }
  trap down EXIT
  trap 'exit 130' INT
  trap 'exit 143' TERM
  up
  "$@"
  ;;
*)
  echo "usage: $0 up|down|exec|run <cmd...>" >&2
  exit 2
  ;;
esac
