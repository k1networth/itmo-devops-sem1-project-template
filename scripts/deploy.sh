#!/usr/bin/env bash
set -euo pipefail

image=$1
with_images=$2
test_flag=$3
cloud_status=0
cloud-init status --wait >/dev/null || cloud_status=$?
if ((cloud_status != 0 && cloud_status != 2)); then
    echo "cloud-init failed (exit $cloud_status)" >&2
    exit 1
fi
if ! { docker compose version && command -v psql && command -v zip && command -v unzip && command -v curl; } >/dev/null 2>&1; then
    export DEBIAN_FRONTEND=noninteractive
    apt-get -o Acquire::Retries=3 -o DPkg::Lock::Timeout=180 update
    apt-get -o Acquire::Retries=3 -o DPkg::Lock::Timeout=180 install -y \
        docker.io docker-compose-v2 ca-certificates curl zip unzip postgresql-client
fi
systemctl enable --now docker
if [[ $with_images == yes ]]; then
    trap 'rm -f -- images.tar' EXIT
    docker load --input images.tar
    rm -f -- images.tar
    trap - EXIT
fi
if [[ -z $image ]]; then
    image=itmo-prices:worktree
    APP_IMAGE="$image" bash scripts/prepare.sh
fi
export APP_IMAGE="$image"
docker compose up -d --wait --wait-timeout 120
curl -fsS --retry 20 --retry-connrefused --retry-delay 1 --max-time 5 \
    'http://127.0.0.1:8080/api/v0/prices?end=0001-01-01' -o /dev/null
printf 'APP_IMAGE=%s\n' "$image" > .env
ln -sfnT -- "${PWD##*/}" ../current
if [[ $test_flag == --test ]]; then
    root=$PWD
    test_dir=$(mktemp -d)
    trap 'rm -rf -- "$test_dir"' EXIT
    cd "$test_dir"
    for level in 1 2 3; do
        bash "$root/scripts/tests.sh" "$level"
    done
    python3 "$root/scripts/verify.py"
fi
