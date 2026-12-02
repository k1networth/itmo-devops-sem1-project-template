#!/usr/bin/env bash
set -euo pipefail

if [[ $# -gt 1 || ( $# -eq 1 && $1 != --test ) ]]; then
    echo "Usage: bash scripts/run.sh [--test]" >&2
    exit 2
fi
: "${YC_FOLDER_ID:?Set YC_FOLDER_ID}" "${YC_SUBNET_ID:?Set YC_SUBNET_ID}" "${SSH_KEY_FILE:?Set SSH_KEY_FILE}"
cd "$(dirname "$0")/.."
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
ssh-keygen -y -P '' -f "$SSH_KEY_FILE" > "$tmp/deploy.pub"

vm_name=itmo-sem1-prices
yc_json() { yc "$@" --folder-id "$YC_FOLDER_ID" --format json; }
instances=$(yc_json compute instance list)
vm=$(jq -c --arg name "$vm_name" '.[] | select(.name == $name)' <<< "$instances")
if [[ -z $vm ]]; then
    zone=$(yc_json vpc subnet get --id "$YC_SUBNET_ID" | jq -er '.zone_id')
    nic="subnet-id=$YC_SUBNET_ID,nat-ip-version=ipv4"
    if [[ -n ${YC_SECURITY_GROUP_ID:-} ]]; then
        nic+=",security-group-ids=$YC_SECURITY_GROUP_ID"
    fi
    echo "Creating $vm_name in $zone" >&2
    vm=$(yc_json compute instance create --name "$vm_name" --labels project=itmo-sem1-prices \
        --zone "$zone" --platform-id standard-v3 --cores 2 --core-fraction 20 --memory 2GB \
        --create-boot-disk image-folder-id=standard-images,image-family=ubuntu-2404-lts,type=network-hdd,size=10GB,auto-delete=true \
        --network-interface "$nic" --ssh-key "$tmp/deploy.pub")
else
    if ! jq -e --arg subnet "$YC_SUBNET_ID" \
        '.labels.project == "itmo-sem1-prices" and .network_interfaces[0].subnet_id == $subnet' \
        <<< "$vm" >/dev/null; then
        echo "Existing $vm_name has a different project label or subnet. Check YC_FOLDER_ID and YC_SUBNET_ID." >&2
        exit 1
    fi
fi
id=$(jq -er '.id' <<< "$vm")
if [[ $(jq -r '.status' <<< "$vm") == STOPPED ]]; then
    yc_json compute instance start --id "$id" >/dev/null
fi
vm=$(yc_json compute instance get --id "$id")
ip=$(jq -er '.network_interfaces[0].primary_v4_address.one_to_one_nat.address' <<< "$vm")
echo "VM $vm_name ($id) at $ip" >&2

for ((attempt=1; attempt<=45; attempt++)); do
    if yc compute instance get-serial-port-output --id "$id" --folder-id "$YC_FOLDER_ID" > "$tmp/serial"; then
        sed -n '/BEGIN SSH HOST KEY KEYS/,/END SSH HOST KEY KEYS/p' "$tmp/serial" |
            awk -v ip="$ip" '{for (i=1; i<NF; i++) if ($i == "ssh-ed25519") print ip, $i, $(i+1)}' > "$tmp/known_hosts"
        if ssh-keygen -lf "$tmp/known_hosts" >/dev/null 2>&1; then break; fi
    fi
    sleep 4
done
if ((attempt > 45)); then
    echo "Could not verify the SSH host key against the serial console of $id." >&2
    exit 1
fi
echo "Verified SSH host key for $vm_name" >&2
ssh_cmd=(ssh -i "$SSH_KEY_FILE" -o IdentitiesOnly=yes -o BatchMode=yes -o ConnectTimeout=15
    -o ControlMaster=auto -o ControlPersist=30 -o "ControlPath=$tmp/ssh"
    -o ServerAliveInterval=20 -o ServerAliveCountMax=6 -o StrictHostKeyChecking=yes
    -o "UserKnownHostsFile=$tmp/known_hosts" "yc-user@$ip")
for ((attempt=1; attempt<=6; attempt++)); do
    if "${ssh_cmd[@]}" 'mkdir -p ~/itmo-prices' </dev/null; then
        break
    fi
    sleep 3
done
if ((attempt > 6)); then
    echo "SSH login as yc-user failed on $ip." >&2
    exit 1
fi
files=(compose.yaml scripts/deploy.sh scripts/verify.py)
if [[ -z ${APP_IMAGE:-} ]]; then
    go mod vendor -o "$tmp/vendor"
    files+=(Dockerfile .dockerignore go.mod go.sum ./*.go scripts/prepare.sh)
    files+=(-C "$tmp" vendor)
fi
mkdir -p "$tmp/scripts"
sed 's/\r$//' scripts/tests.sh > "$tmp/scripts/tests.sh"
files+=(-C "$tmp" scripts/tests.sh)
with_images=no
if [[ -n ${IMAGE_ARCHIVE:-} ]]; then
    cp --reflink=auto -- "$IMAGE_ARCHIVE" "$tmp/images.tar"
    files+=(images.tar)
    with_images=yes
fi
release=$("${ssh_cmd[@]}" 'mktemp -d ~/itmo-prices/release.XXXXXXXX' </dev/null)
printf -v upload_cmd 'tar -xf - -C %q' "$release"
if ! tar -cf - "${files[@]}" | "${ssh_cmd[@]}" "$upload_cmd"; then
    printf -v cleanup_cmd 'rm -f -- %q' "$release/images.tar"
    "${ssh_cmd[@]}" "$cleanup_cmd"
    exit 1
fi
printf -v remote 'cd %q && flock ../.deploy.lock sudo -n bash scripts/deploy.sh %q %q %q' \
    "$release" "${APP_IMAGE:-}" "$with_images" "${1:-}"
"${ssh_cmd[@]}" "$remote" </dev/null >&2
printf '%s\n' "$ip"
