#!/usr/bin/env bash
set -euo pipefail
umask 077

checksum() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$@"
  else
    shasum -a 256 "$@"
  fi
}

# ShareFUN 2.0 — Full Disaster-Recovery Backup (SQLite DB + .instance.key + storage/blobs/ + manifest)
# Acquires gc_blob_purge_pause lock during copy so live GC cannot unlink blobs referenced by the DB snapshot!
# Usage: SHAREFUN_DATA_DIR=/path/to/data SHAREFUN_BIN=./bin/sharefun ./deploy/backup-full.sh [dest_dir]

DATA_DIR="${SHAREFUN_DATA_DIR:-./data}"
BIN="${SHAREFUN_BIN:-./bin/sharefun}"
OUT_ROOT="${1:-${DATA_DIR}/backups/full}"
STAMP="$(date -u +%Y%m%dT%H%M%SZ)"
TARGET="${OUT_ROOT}/sharefun-full-${STAMP}"

mkdir -p "${TARGET}/storage/blobs"
chmod 700 "${TARGET}"

cleanup() {
  SHAREFUN_DATA_DIR="${DATA_DIR}" "${BIN}" gc-lock --release >/dev/null 2>&1 || true
}
trap cleanup EXIT

echo "[1/5] Acquiring GC blob-purge pause lock..."
SHAREFUN_DATA_DIR="${DATA_DIR}" "${BIN}" gc-lock --acquire --ttl 3600

echo "[2/5] Creating verified online SQLite snapshot..."
SHAREFUN_DATA_DIR="${DATA_DIR}" "${BIN}" backup --out "${TARGET}/sharefun.db"

echo "[3/5] Copying .instance.key (0600) & generating blob manifest..."
if [[ ! -f "${DATA_DIR}/meta/.instance.key" ]]; then
  echo "ERROR: ${DATA_DIR}/meta/.instance.key not found" >&2
  exit 1
fi
cp -p "${DATA_DIR}/meta/.instance.key" "${TARGET}/.instance.key"
chmod 600 "${TARGET}/.instance.key"
SHAREFUN_DATA_DIR="${DATA_DIR}" "${BIN}" backup-manifest --out "${TARGET}/blobs-manifest.json"

echo "[4/5] Copying physical storage/blobs/..."
if [[ -d "${DATA_DIR}/storage/blobs" ]]; then
  if command -v rsync >/dev/null 2>&1; then
    rsync -a "${DATA_DIR}/storage/blobs/" "${TARGET}/storage/blobs/"
  else
    cp -Rp "${DATA_DIR}/storage/blobs/." "${TARGET}/storage/blobs/"
  fi
fi

echo "[5/5] Writing SHA-256 verification sums..."
(cd "${TARGET}" && checksum sharefun.db .instance.key blobs-manifest.json > SHA256SUMS)
chmod 600 "${TARGET}/SHA256SUMS"

echo "OK: Full disaster-recovery backup complete at ${TARGET}"
