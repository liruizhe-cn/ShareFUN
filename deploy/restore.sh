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

# ShareFUN 2.0 — Verified Restore Script
# Restores a full backup directory into a clean target DATA_DIR and runs `sharefun verify-restore`.
# Usage: SHAREFUN_BIN=./bin/sharefun ./deploy/restore.sh <backup_dir> <target_data_dir>

if [[ $# -lt 2 ]]; then
  echo "Usage: $0 <backup_dir> <target_data_dir>" >&2
  exit 2
fi

BACKUP_DIR="$1"
TARGET_DATA_DIR="$2"
BIN="${SHAREFUN_BIN:-./bin/sharefun}"

if [[ ! -f "${BACKUP_DIR}/sharefun.db" || ! -f "${BACKUP_DIR}/.instance.key" ]]; then
  echo "ERROR: backup directory missing sharefun.db or .instance.key" >&2
  exit 1
fi

[[ -d "${BACKUP_DIR}/storage/blobs" && -s "${BACKUP_DIR}/SHA256SUMS" ]] || { echo "Full backup and checksums required" >&2; exit 1; }
if [[ -f "${BACKUP_DIR}/SHA256SUMS" ]]; then
  echo "[1/5] Verifying backup SHA256SUMS..."
  (cd "${BACKUP_DIR}" && checksum -c SHA256SUMS)
fi

if [[ -L "$TARGET_DATA_DIR" || ( -e "$TARGET_DATA_DIR" && ( ! -d "$TARGET_DATA_DIR" || -n "$(ls -A -- "$TARGET_DATA_DIR")" ) ) ]]; then
  echo "ERROR: restore requires a new or empty target directory" >&2
  exit 1
fi

echo "[2/5] Preparing clean target directory structure..."
mkdir -p "${TARGET_DATA_DIR}/meta" "${TARGET_DATA_DIR}/backups" \
         "${TARGET_DATA_DIR}/storage/blobs" "${TARGET_DATA_DIR}/storage/staging" \
         "${TARGET_DATA_DIR}/storage/trash" "${TARGET_DATA_DIR}/storage/quarantine" "${TARGET_DATA_DIR}/tmp"
chmod 700 "${TARGET_DATA_DIR}" "${TARGET_DATA_DIR}/meta"

echo "[3/5] Restoring sharefun.db, .instance.key, and storage/blobs/..."
cp -p "${BACKUP_DIR}/sharefun.db" "${TARGET_DATA_DIR}/meta/sharefun.db"
cp -p "${BACKUP_DIR}/.instance.key" "${TARGET_DATA_DIR}/meta/.instance.key"
chmod 600 "${TARGET_DATA_DIR}/meta/sharefun.db" "${TARGET_DATA_DIR}/meta/.instance.key"

if [[ -d "${BACKUP_DIR}/storage/blobs" ]]; then
  if command -v rsync >/dev/null 2>&1; then
    rsync -a "${BACKUP_DIR}/storage/blobs/" "${TARGET_DATA_DIR}/storage/blobs/"
  else
    cp -Rp "${BACKUP_DIR}/storage/blobs/." "${TARGET_DATA_DIR}/storage/blobs/"
  fi
fi

echo "[4/5] Running sharefun verify-restore (SQLite integrity + FK + v3 invariants + .instance.key decryption + blob SHA-256)..."
SHAREFUN_DATA_DIR="${TARGET_DATA_DIR}" "${BIN}" verify-restore

echo "[5/5] Running sharefun sanitize-restored-auth (revoking restored sessions and open invites)..."
SHAREFUN_DATA_DIR="${TARGET_DATA_DIR}" "${BIN}" sanitize-restored-auth

echo "OK: Restore verified and hardened cleanly at ${TARGET_DATA_DIR}"
