import { useState, useEffect } from 'react'
import { createRoot } from 'react-dom/client'
import { ChevronRight, Link2, Moon, SlidersHorizontal, Sun } from 'lucide-react'
import { BrandMark } from '../src/components/BrandMark'
import { TransferStage, MODE_META } from '../src/components/TransferStage'
import { DialogSheet } from '../src/components/DialogSheet'
import { FileThumb } from '../src/components/FileThumb'
import { QRModal } from '../src/components/QRModal'
import { LinkHandoff } from '../src/components/LinkHandoff'
import type { TransferMode, SpaceDTO, SpaceLinkDTO } from '../src/types'
import '../src/index.css'
import '../src/workspace.css'
import '../src/layout.css'
import './preview.css'

const modes: TransferMode[] = ['send', 'receive', 'relay']
const labels = {
  send: '一条下载链接，交给接收文件的人。',
  receive: '对方打开链接就能上传，只有你能查看。',
  relay: '上传和下载各用一条链接，彼此独立。',
}
const names = { send: '镰仓 · 海岸线拍摄手记.txt', receive: '摄影组 · 固定收件箱', relay: '钴蓝 · 视觉研究' }
function example(mode: TransferMode): SpaceDTO {
  const sample = (role: 'upload' | 'download', prefix: string): SpaceLinkDTO => {
    const path = '/' + prefix + '/sf_' + prefix + '_Calvin_27Q4-Atelier_02'
    return {
      id: prefix,
      role,
      token: '',
      path,
      url: 'https://sharefun.example' + path,
      prefix,
      paused: false,
      revoked: false,
    }
  }
  return {
    mode,
    id: mode,
    title: names[mode],
    links:
      mode === 'relay'
        ? [sample('upload', 'u'), sample('download', 'd')]
        : mode === 'send'
          ? [sample('download', 's')]
          : [sample('upload', 'r')],
    bidirectional: false,
    status: 'active',
    intake_state: 'open',
    one_time_consumed: false,
    has_passcode: false,
    receive_policy: 'multi',
    retention_policy: 'retain',
    created_at: 0,
    updated_at: 0,
    used_bytes: 0,
    reserved_bytes: 0,
    note: '',
    max_total_bytes: 0,
    max_file_bytes: 0,
    max_files: 0,
    max_downloads: 0,
    file_count: mode === 'receive' ? 0 : 1,
    ready_count: mode === 'receive' ? 0 : 1,
    downloadable_count: mode === 'receive' ? 0 : 1,
  }
}
function Preview() {
  const [mode, setMode] = useState<TransferMode>('send')
  const [dark, setDark] = useState(false)
  const [space, setSpace] = useState<SpaceDTO | null>(null)
  const [amount, setAmount] = useState<number>()

  const [playing, setPlaying] = useState(false)
  useEffect(() => {
    if (!playing) return
    let frame = 0
    const start = performance.now()
    const draw = (time: number) => {
      const fraction = Math.min(1, Math.max(0, (time - start) / 4400))
      setAmount(fraction)
      if (fraction < 1) frame = requestAnimationFrame(draw)
      else setPlaying(false)
    }
    frame = requestAnimationFrame(draw)
    return () => cancelAnimationFrame(frame)
  }, [playing])
  const demo = () => {
    if (amount != null) {
      setPlaying(false)
      setAmount(undefined)
      return
    }
    const reduce = matchMedia('(prefers-reduced-motion: reduce)').matches
    setAmount(reduce ? 0.45 : 0)
    setPlaying(!reduce)
  }
  const [qr, setQR] = useState<{ title: string; url: string; onCopy: () => void } | null>(null)
  const open = (m: TransferMode) => {
    setSpace(example(m))
  }
  const toggle = () => {
    document.documentElement.classList.toggle('dark', !dark)
    setDark(!dark)
  }
  return (
    <>
      <header className="sf-header">
        <div className="brand">
          <BrandMark />
          <span>ShareFUN</span>
        </div>
        <div className="right">
          <small>2.0 体验</small>
          <button className="icon" aria-label="切换外观" onClick={toggle}>
            {dark ? <Sun /> : <Moon />}
          </button>
        </div>
      </header>
      <main>
        <TransferStage
          mode={mode}
          dark={dark}
          onModeChange={setMode}
          allowedModes={modes}
          overallUploadProgress={amount}
          activeName={amount == null ? undefined : '丝带习作.png'}
          activePercent={amount == null ? undefined : amount * 100}
          activeState={amount === 1 ? 'ready' : 'uploading'}
        >
          <div className="copy">
            <div className="in" key={mode}>
              <h1>{MODE_META[mode].title}</h1>
              <p className="lead">{labels[mode]}</p>
            </div>
            <div className="acts">
              <button className="primary" onClick={() => open(mode)}>
                <Link2 />
                {mode === 'relay' ? '查看 A、B 链接' : '查看示例链接'}
              </button>
              <button className="alt" onClick={demo}>
                <SlidersHorizontal />
                {amount == null ? '动效预览' : '退出预览'}
              </button>
            </div>
            {amount != null ? (
              <label className="motion-control">
                模拟进度
                <input
                  aria-label="模拟进度"
                  type="range"
                  min="0"
                  max="100"
                  value={Math.round(amount * 100)}
                  onChange={(e) => {
                    setPlaying(false)
                    setAmount(Number(e.target.value) / 100)
                  }}
                />
                <span>{Math.round(amount * 100)}%</span>
              </label>
            ) : (
              <div className="preview-note">仅演示界面与复制，不会上传文件。</div>
            )}
          </div>
        </TransferStage>
        <div className="between section">
          <h2>分享示例</h2>
          <small>打开链接后可核对复制</small>
        </div>
        <div className="rows">
          {modes.map((m) => (
            <button
              className="preview-row"
              key={m}
              onClick={() => {
                setMode(m)
                open(m)
              }}
            >
              <FileThumb kind={m === 'send' ? 'doc' : m === 'receive' ? 'folder' : 'image'} />
              <span className="ellipsis">{names[m]}</span>
              <small>{MODE_META[m].short}</small>
              <ChevronRight />
            </button>
          ))}
        </div>
      </main>
      <footer className="sf-footer">
        <span>ShareFUN by Calvin</span>
        <span>离线交互预览</span>
      </footer>
      {space && (
        <DialogSheet open title={space.title} onClose={() => setSpace(null)}>
          <p>示例链接仅用于演示。点「核对剪贴板」后可粘贴检查。</p>
          <LinkHandoff
            space={space}
            busy={false}
            onQR={(title, url, onCopy) => setQR({ title, url, onCopy })}
            onAction={(link, action) => {
              setSpace({
                ...space,
                links: space.links.map((l) => {
                  if (l.id !== link.id) return l
                  if (action === 'rotate') return { ...l, url: l.url + 'x', id: l.id + 'x' }
                  if (action === 'revoke') return { ...l, revoked: true }
                  return { ...l, paused: action === 'pause' }
                }),
              })
            }}
          />
          {space.links.some((l) => l.revoked) && (
            <button className="wide" onClick={() => open(space.mode)}>
              重置示例
            </button>
          )}
        </DialogSheet>
      )}
      {qr && (
        <QRModal onCopy={qr.onCopy} title={qr.title + ' · 示例'} url={qr.url} onClose={() => setQR(null)} />
      )}
    </>
  )
}
createRoot(document.getElementById('root')!).render(<Preview />)
