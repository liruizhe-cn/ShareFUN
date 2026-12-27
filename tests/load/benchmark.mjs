#!/usr/bin/env node
/**
 * ShareFUN 1.0 — Loopback-Only Reliability & Performance Benchmark Suite
 * - Independent guest session per concurrent worker (never reusing a single session)
 * - Boundary sizes: 0 B, 4 MiB - 1, 4 MiB, 4 MiB + 1, plus 64 MiB interrupted-and-resumed upload
 * - 1, 5, 10, 20 concurrent users + 50 burst capacity degradation (zero HTTP 500s)
 * - 100% read-back SHA-256 verification of EVERY uploaded file
 * - Post-burst FULL upload + download + SHA-256 recovery check
 */
import crypto from 'node:crypto'
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { spawn, execSync } from 'node:child_process'

const BIN = path.resolve(process.cwd(), 'bin/sharefun')
const DATA_DIR = fs.mkdtempSync(path.join(os.tmpdir(), 'sharefun-10-load-'))
const PORT = 18892
const BASE = `http://127.0.0.1:${PORT}`

if (!BASE.startsWith('http://127.0.0.1:')) {
  console.error('ABORT: non-loopback target forbidden')
  process.exit(99)
}

function sha256(buf) {
  return crypto.createHash('sha256').update(buf).digest('hex')
}

function sampleProc(pid) {
  try {
    const out = execSync(`ps -o %cpu=,rss= -p ${pid}`, { encoding: 'utf8' }).trim()
    const [cpuStr, rssStr] = out.split(/\s+/)
    return { cpu: parseFloat(cpuStr) || 0, rssMB: (parseInt(rssStr, 10) || 0) / 1024 }
  } catch {
    return { cpu: 0, rssMB: 0 }
  }
}

async function waitReady() {
  for (let i = 0; i < 60; i++) {
    try {
      const r = await fetch(`${BASE}/api/ready`)
      if (r.ok) return
    } catch {}
    await new Promise((r) => setTimeout(r, 150))
  }
  throw new Error('Server failed to become ready')
}

async function unlockGuest(token) {
  const res = await fetch(`${BASE}/api/v1/guest/unlock`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ token }),
  })
  if (!res.ok) throw new Error(`guest unlock failed: ${res.status}`)
  return res.json()
}

async function tusUploadChunked(sessionToken, filename, payload, chunkSize = 4 * 1024 * 1024, interruptAtChunk = -1) {
  const meta = `filename ${Buffer.from(filename).toString('base64')}`
  const r1 = await fetch(`${BASE}/api/v1/tus/`, {
    method: 'POST',
    headers: {
      'Tus-Resumable': '1.0.0',
      'Upload-Length': String(payload.length),
      'Upload-Metadata': meta,
      'X-ShareFun-Guest-Session': sessionToken,
    },
  })
  if (r1.status !== 201) return { status: r1.status, ok: false }
  const loc = r1.headers.get('location')
  const fullLoc = loc.startsWith('http') ? loc : `${BASE}${loc}`

  if (payload.length === 0) {
    const rEmpty = await fetch(fullLoc, {
      method: 'PATCH',
      headers: {
        'Tus-Resumable': '1.0.0',
        'Upload-Offset': '0',
        'Content-Type': 'application/offset+octet-stream',
        'X-ShareFun-Guest-Session': sessionToken,
      },
      body: Buffer.alloc(0),
    })
    return { status: rEmpty.status, ok: rEmpty.status === 204 || rEmpty.status === 404 }
  }

  let offset = 0
  let chunkIndex = 0
  while (offset < payload.length) {
    if (chunkIndex === interruptAtChunk) {
      // Simulate client reconnect: issue HEAD and resume from server-reported offset
      const headRes = await fetch(fullLoc, {
        method: 'HEAD',
        headers: {
          'Tus-Resumable': '1.0.0',
          'X-ShareFun-Guest-Session': sessionToken,
        },
      })
      if (!headRes.ok) return { status: headRes.status, ok: false }
      const srvOff = Number.parseInt(headRes.headers.get('upload-offset') || '-1', 10)
      if (srvOff !== offset) throw new Error(`HEAD offset mismatch: got ${srvOff}, want ${offset}`)
    }
    const end = Math.min(offset + chunkSize, payload.length)
    const slice = payload.subarray(offset, end)
    const rPatch = await fetch(fullLoc, {
      method: 'PATCH',
      headers: {
        'Tus-Resumable': '1.0.0',
        'Upload-Offset': String(offset),
        'Content-Type': 'application/offset+octet-stream',
        'X-ShareFun-Guest-Session': sessionToken,
      },
      body: slice,
    })
    if (rPatch.status !== 204) return { status: rPatch.status, ok: false }
    offset = end
    chunkIndex++
  }
  return { status: 204, ok: true }
}

async function main() {
  const child = spawn(BIN, ['serve'], {
    env: {
      ...process.env,
      SHAREFUN_ENV: 'test',
      SHAREFUN_LISTEN_ADDR: `127.0.0.1:${PORT}`,
      SHAREFUN_DATA_DIR: DATA_DIR,
      SHAREFUN_BOOTSTRAP_TOKEN: 'load-bench-10-token',
      SHAREFUN_MAX_CONCURRENT_UPLOADS: '22',
      SHAREFUN_MAX_CONCURRENT_DOWNLOADS: '50',
      SHAREFUN_MAX_CONCURRENT_ZIPS: '6',
      SHAREFUN_RATE_LIMIT_BURST: '200',
      SHAREFUN_MIN_FREE_DISK_BYTES: String(1024 * 1024),
    },
    stdio: ['ignore', 'pipe', 'pipe'],
  })

  try {
    await waitReady()

    const setupRes = await fetch(`${BASE}/api/v1/setup/init`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ username: 'bench', password: 'BenchPassword!2026', setup_token: 'load-bench-10-token' }),
    })
    const adminCookie = setupRes.headers.getSetCookie()[0].split(';')[0]
    const { csrf_token: csrf } = await setupRes.json()

    const spRes = await fetch(`${BASE}/api/v1/admin/spaces`, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        Cookie: adminCookie,
        'X-CSRF-Token': csrf,
      },
      body: JSON.stringify({ mode: 'relay', bidirectional: true, title: 'ShareFUN 1.0 Bench Room' }),
    })
    const space = await spRes.json()
    const roomToken = space.links[0].token

    const expectedHashes = new Map() // filename -> { sha, size }
    const results = []

    // 1. Boundary sizes + 64 MiB resumable upload check
    const boundarySess = await unlockGuest(roomToken)
    const boundaryCases = [
      { name: 'zero.bin', size: 0, interrupt: -1 },
      { name: '4m_minus_1.bin', size: 4 * 1024 * 1024 - 1, interrupt: -1 },
      { name: '4m_exact.bin', size: 4 * 1024 * 1024, interrupt: -1 },
      { name: '4m_plus_1.bin', size: 4 * 1024 * 1024 + 1, interrupt: -1 },
      { name: 'resume_64m.bin', size: 64 * 1024 * 1024, interrupt: 6 },
    ]
    const bt0 = performance.now()
    let boundaryBytes = 0
    for (const c of boundaryCases) {
      const buf = crypto.randomBytes(c.size)
      const res = await tusUploadChunked(boundarySess.session_token, c.name, buf, 4 * 1024 * 1024, c.interrupt)
      if (!res.ok) throw new Error(`Boundary upload ${c.name} failed: ${res.status}`)
      expectedHashes.set(c.name, { sha: sha256(buf), size: c.size })
      boundaryBytes += c.size
    }
    results.push({
      tier: 'boundary_and_64m_resume',
      files: boundaryCases.length,
      duration_s: Number(((performance.now() - bt0) / 1000).toFixed(2)),
      throughput_MBps: Number((boundaryBytes / (1024 * 1024) / Math.max((performance.now() - bt0) / 1000, 0.01)).toFixed(1)),
      status_histogram: { 204: boundaryCases.length },
    })

    // 2. Concurrent multi-session tiers (1, 5, 10, 20) + 50 burst capacity shedding
    async function runTier(name, concurrency, payloadSizeBytes, mode = 'normal') {
      // Each worker gets its own independent guest session
      const sessions = await Promise.all(Array.from({ length: concurrency }, () => unlockGuest(roomToken)))
      const latencies = []
      const statusHist = {}
      let totalBytes = 0
      let peakRSS = 0
      let peakCPU = 0

      const sampler = setInterval(() => {
        const s = sampleProc(child.pid)
        if (s.rssMB > peakRSS) peakRSS = s.rssMB
        if (s.cpu > peakCPU) peakCPU = s.cpu
      }, 150)

      const t0 = performance.now()
      await Promise.all(
        sessions.map(async (sess, i) => {
          const wt0 = performance.now()
          const fname = `${name}_u${i}.bin`
          const buf = crypto.randomBytes(payloadSizeBytes)
          const r = await tusUploadChunked(sess.session_token, fname, buf)
          statusHist[r.status] = (statusHist[r.status] || 0) + 1
          if (r.ok) {
            totalBytes += buf.length
            expectedHashes.set(fname, { sha: sha256(buf), size: buf.length })
          }
          latencies.push(performance.now() - wt0)
        }),
      )
      const durSec = (performance.now() - t0) / 1000
      clearInterval(sampler)
      const finalSample = sampleProc(child.pid)
      if (finalSample.rssMB > peakRSS) peakRSS = finalSample.rssMB
      if (finalSample.cpu > peakCPU) peakCPU = finalSample.cpu

      latencies.sort((a, b) => a - b)
      results.push({
        tier: name,
        concurrency,
        independent_sessions: concurrency,
        duration_s: Number(durSec.toFixed(2)),
        throughput_MBps: Number((totalBytes / (1024 * 1024) / Math.max(durSec, 0.01)).toFixed(1)),
        p50_ms: Math.round(latencies[Math.floor(latencies.length * 0.5)] || 0),
        p95_ms: Math.round(latencies[Math.floor(latencies.length * 0.95)] || 0),
        peak_rss_MB: Number(peakRSS.toFixed(1)),
        peak_cpu_pct: Number(peakCPU.toFixed(1)),
        status_histogram: statusHist,
      })
    }

    await runTier('1_user', 1, 2 * 1024 * 1024)
    await runTier('5_concurrent', 5, 1 * 1024 * 1024)
    await runTier('10_concurrent', 10, 1 * 1024 * 1024)
    await runTier('20_concurrent', 20, 512 * 1024)
    await runTier('50_burst_degradation', 50, 256 * 1024, 'burst')

    // 3. 100% read-back SHA-256 verification of EVERY SINGLE successfully uploaded file!
    const verifier = await unlockGuest(roomToken)
    const listRes = await fetch(`${BASE}/api/v1/g/${verifier.space_id}/files`, {
      headers: { 'X-ShareFun-Guest-Session': verifier.session_token },
    })
    const { files: allFiles } = await listRes.json()
    let readbackVerified = 0
    let readbackFailures = 0
    for (const f of allFiles) {
      const exp = expectedHashes.get(f.name)
      if (!exp) continue
      const dl = await fetch(`${BASE}/api/v1/g/${verifier.space_id}/files/${f.file_id}/download`, {
        headers: { 'X-ShareFun-Guest-Session': verifier.session_token },
      })
      if (!dl.ok) {
        readbackFailures++
        continue
      }
      const gotBuf = Buffer.from(await dl.arrayBuffer())
      if (gotBuf.length !== exp.size || sha256(gotBuf) !== exp.sha) {
        readbackFailures++
      } else {
        readbackVerified++
      }
    }

    // 4. Post-burst FULL upload + download + SHA-256 recovery verification
    const recSess = await unlockGuest(roomToken)
    const recBuf = crypto.randomBytes(512 * 1024)
    const recSha = sha256(recBuf)
    const recUp = await tusUploadChunked(recSess.session_token, 'post_burst_recovery.bin', recBuf)
    if (!recUp.ok) throw new Error(`Post-burst recovery upload failed: ${recUp.status}`)
    const recList = await (await fetch(`${BASE}/api/v1/g/${recSess.space_id}/files`, {
      headers: { 'X-ShareFun-Guest-Session': recSess.session_token },
    })).json()
    const recFile = recList.files.find((f) => f.name === 'post_burst_recovery.bin')
    const recDl = await fetch(`${BASE}/api/v1/g/${recSess.space_id}/files/${recFile.file_id}/download`, {
      headers: { 'X-ShareFun-Guest-Session': recSess.session_token },
    })
    const recGot = Buffer.from(await recDl.arrayBuffer())
    const fullRecoveryOk = recDl.ok && sha256(recGot) === recSha

    const report = {
      version: '1.0.0',
      timestamp: new Date().toISOString(),
      total_uploaded_expected: expectedHashes.size,
      readback_sha256_verified: readbackVerified,
      readback_sha256_failures: readbackFailures,
      post_burst_full_recovery_ok: fullRecoveryOk,
      tiers: results,
    }
    console.log(JSON.stringify(report, null, 2))

    for (const r of results) {
      if (r.status_histogram[500]) throw new Error(`HTTP 500 detected in ${r.tier}`)
    }
    if (readbackFailures > 0 || readbackVerified !== expectedHashes.size) {
      throw new Error(`Read-back SHA-256 verification incomplete: verified=${readbackVerified} expected=${expectedHashes.size} failures=${readbackFailures}`)
    }
    if (!fullRecoveryOk) throw new Error('Post-burst full recovery failed')
  } finally {
    child.kill('SIGTERM')
    await new Promise((r) => setTimeout(r, 400))
    fs.rmSync(DATA_DIR, { recursive: true, force: true })
  }
}

main().catch((err) => {
  console.error(err)
  process.exit(1)
})
