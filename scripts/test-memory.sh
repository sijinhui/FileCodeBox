#!/usr/bin/env bash
# Run a disposable local-storage instance. Use the same workload for both
# versions, including the original form, chunk and presign APIs.
set -euo pipefail

image=${1:-filecodebox:memory-test}
limit=${2:-64m}
work=$(mktemp -d)
cid=''
cleanup() {
  if [[ -n $cid ]]; then
    docker inspect --format 'OOMKilled={{.State.OOMKilled}}' "$cid" || true
    docker stop -t 5 "$cid" >/dev/null || true
    docker rm -v "$cid" >/dev/null || true
  fi
  rm -r -- "$work"
}
trap cleanup EXIT

options=(-d -p 127.0.0.1::12345 -v /app/data)
if [[ "$limit" != unlimited ]]; then
  options+=(--memory "$limit" --memory-swap "$limit")
fi
cid=$(docker run "${options[@]}" "$image")
if [[ "$limit" == unlimited ]]; then
  test "$(docker inspect --format '{{.HostConfig.Memory}}' "$cid")" = 0
fi

wait_ready() {
  base="http://$(docker port "$cid" 12345/tcp)"
  for ((i=0;i<80;i++)); do
    if curl -fs "$base/" >/dev/null; then return; fi
    sleep 0.25
  done
  docker logs --tail 5 "$cid"
  return 1
}

sample() {
  printf '%-22s ' "$1"
  docker stats --no-stream --format '{{.MemUsage}}' "$cid"
  docker exec "$cid" sh -c '
    grep -E "^Vm(HWM|RSS):" /proc/1/status
    if test -r /sys/fs/cgroup/memory.events; then
      grep -E "^oom(_kill)? " /sys/fs/cgroup/memory.events
      grep -q "^oom_kill 0$" /sys/fs/cgroup/memory.events
    fi'
}

restart_server() {
  docker restart "$cid" >/dev/null
  wait_ready
  curl -fsS "$base/api/v1/config" | jq -e '.detail.config.enable_chunk == 1' >/dev/null
  curl -fsS "$base/health" | jq -e '.detail.status == "ok"' >/dev/null
  sleep 5
}

upload_form() {
  curl -fsS -F "file=@$work/ten.bin" "$base/share/file/" | jq -er '.detail.code'
}

verify_download() {
  curl -fsS -G --data-urlencode "code=$1" "$base/share/select/" -o "$work/received"
  cmp "$2" "$work/received"
}

wait_ready
password=$(openssl rand -hex 16)
curl -fsS -H 'Accept: application/json' --data "admin_password=$password&confirm_password=$password" \
  --data 'site_name=Bench&open_upload=1&enable_chunk=1&upload_size_value=128&upload_size_unit=MB&expire_style=day&upload_count=500' \
  "$base/setup" | jq -e '.detail.ok' >/dev/null

dd if=/dev/urandom of="$work/ten.bin" bs=1048576 count=10 2>/dev/null
dd if=/dev/urandom of="$work/big.bin" bs=1048576 count=100 2>/dev/null
restart_server
sample idle
code=$(upload_form)
sample single-10MiB
verify_download "$code" "$work/ten.bin"

restart_server
sample idle-restart
upload_form >"$work/a" & first=$!
upload_form >"$work/b" & second=$!
wait "$first"
wait "$second"
sample concurrent-2x10MiB
verify_download "$(cat "$work/a")" "$work/ten.bin"
verify_download "$(cat "$work/b")" "$work/ten.bin"

hash=$(openssl dgst -sha256 -r "$work/big.bin" | cut -d' ' -f1)
id=$(curl -fsS --data "file_name=big.bin&file_hash=$hash&file_size=104857600&chunk_size=5242880" \
  "$base/chunk/upload/init/" | jq -er '.detail.upload_id')
for ((i=0;i<20;i++)); do
  dd if="$work/big.bin" of="$work/part" bs=5242880 skip="$i" count=1 2>/dev/null
  curl -fsS -F "chunk=@$work/part" "$base/chunk/upload/chunk/$id/$i" | jq -e '.code == 200' >/dev/null
done
code=$(curl -fsS --data 'expire_style=day&expire_value=1' "$base/chunk/upload/complete/$id" | jq -er '.detail.code')
verify_download "$code" "$work/big.bin"
sample chunk-100MiB

url=$(curl -fsS -H 'Content-Type: application/json' \
  -d '{"file_name":"proxy.bin","file_size":104857600,"expire_style":"day","expire_value":1}' \
  "$base/presign/upload/init" | jq -er '.detail.proxy_upload_url')
code=$(curl -fsS -X PUT -F "file=@$work/big.bin" "$base$url" | jq -er '.detail.code')
verify_download "$code" "$work/big.bin"
sample proxy-100MiB
token=$(curl -fsS -H 'Content-Type: application/json' -d "{\"password\":\"$password\"}" "$base/admin/login" | jq -er '.detail.token')
curl -fsS -H "Authorization: Bearer $token" "$base/admin/verify" | jq -e '.code == 200' >/dev/null
sample login
echo "PASS $image $limit"
