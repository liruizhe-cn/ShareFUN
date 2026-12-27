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

# ShareFUN 2.0 — Metadata-Only Backup (SQLite DB + .instance.key)
# WARNING: Does NOT include storage/blobs/ physical files! Use backup-full.sh for full disaster recovery.
# Usage: SHAREFUN_DATA_DIR=/path/to/data SHAREFUN_BIN=./bin/sharefun ./deploy/backup-metadata.sh [dest_dir]

DATA_DIR="${SHAREFUN_DATA_DIR:-./data}"
BIN="${SHAREFUN_BIN:-./bin/sharefun}"
OUT_ROOT="${1:-${DATA_DIR}/backups/metadata}"
STAMP="$(date -u +%Y%m%dT%H%M%SZ)"
TARGET="${OUT_ROOT}/sharefun-meta-${STAMP}"

mkdir -p "${TARGET}"
chmod 700 "${TARGET}"

echo "[1/3] Creating verified online SQLite snapshot..."
SHAREFUN_DATA_DIR="${DATA_DIR}" "${BIN}" backup --out "${TARGET}/sharefun.db"

echo "[2/3] Copying .instance.key (0600)..."
if [[ ! -f "${DATA_DIR}/meta/.instance.key" ]]; then
  echo "ERROR: ${DATA_DIR}/meta/.instance.key not found" >&2
  exit 1
fi
cp -p "${DATA_DIR}/meta/.instance.key" "${TARGET}/.instance.key"
chmod 600 "${TARGET}/.instance.key"

echo "[3/3] Recording manifest & SHA-256 checksums..."
SHAREFUN_DATA_DIR="${DATA_DIR}" "${BIN}" backup-manifest --out "${TARGET}/blobs-manifest.json"
(cd "${TARGET}" && checksum sharefun.db .instance.key blobs-manifest.json > SHA256SUMS)
chmod 600 "${TARGET}/SHA256SUMS"

echo "OK: Metadata backup complete at ${TARGET}"
echo "NOTE: This backup contains metadata + encryption key ONLY (no storage/blobs/)."
