import { useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { api, useProfileApi, ApiError, prefix, refresh, useAction } from './api'
import {
  Blank,
  Btn,
  Check,
  Choice,
  Input,
  Modal,
  Notice,
  Panel,
  RunnerTag,
  Tag,
  TextField,
  date,
  modes,
  value,
} from './shared'
import type { Connections, Items, LogEntry, Runner } from './types'

export function Remote({ data }: { data: Connections }) {
  if (data.connections_unknown) return <Notice error>{data.connections_warning}</Notice>
  return (
    <Panel>
      <h2>活跃连接 · {data.active_connection_count}</h2>
      {data.connectors?.length ? (
        <div className="scroll">
          <table>
            <thead>
              <tr>
                {['节点', '源 IP', '客户端版本', '建立时间', '客户端 ID'].map((k) => (
                  <th key={k}>{k}</th>
                ))}
              </tr>
            </thead>
            <tbody>
              {data.connectors.map((c, i) => (
                <tr key={c.id || i}>
                  <td>
                    {c.colo_name}
                    {c.is_pending_reconnect && ' · 重连中'}
                  </td>
                  <td>
                    <code>{c.origin_ip}</code>
                  </td>
                  <td>{c.client_version}</td>
                  <td>{date(c.opened_at)}</td>
                  <td>
                    <code>{c.client_id}</code>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : (
        <Blank>暂无连接器详情</Blank>
      )}
    </Panel>
  )
}
export function Process({ runner: r }: { runner: Runner }) {
  return (
    <>
      <div className="row">
        <RunnerTag runner={r} />
        <p>
          PID {r.pid || '—'} · 重启 {r.restart_count} 次 · 启动时间 {date(r.started_at)}
        </p>
      </div>
      <Notice error>{r.last_error}</Notice>
    </>
  )
}
function Logs({ path, onStatus }: { path: string; onStatus: (r: Runner) => void }) {
  const [entries, set] = useState<LogEntry[]>([])
  const [state, connect] = useState('连接中')
  const [level, filter] = useState('')
  const [text, search] = useState('')
  const [live, scroll] = useState(true)
  const view = useRef<HTMLDivElement>(null)
  useEffect(() => {
    let active = true
    let generation = 0
    let boot = ''
    const merge = (id: string, items: LogEntry[]) => {
      set((log) => {
        const known = log[0]?.boot_id === id ? log : []
        return Array.from(new Map([...known, ...items].map((l) => [l.seq, l])).values())
          .sort((a, b) => a.seq - b.seq)
          .slice(-1000)
      })
    }
    const history = () => {
      const current = ++generation
      void api<Items<LogEntry> & { boot_id: string }>(path + '?limit=1000', 'GET')
        .then((data) => {
          if (active && current === generation && (!boot || data.boot_id === boot))
            merge(data.boot_id, data.items)
        })
        .catch(() => {
          if (active && current === generation) toast.error('无法读取历史日志')
        })
    }
    history()
    const source = new EventSource(prefix + path + '/stream', { withCredentials: true })
    source.onopen = () => {
      connect('已连接')
      boot = ''
      history()
    }
    source.onerror = () => {
      connect(source.readyState === EventSource.CLOSED ? '已断开' : '重连中')
      if (source.readyState === EventSource.CLOSED) void api(path + '?limit=1', 'GET').catch(() => {})
    }
    source.addEventListener('status', (e) => {
      const status: Runner = JSON.parse(e.data)
      if (boot !== status.boot_id) {
        boot = status.boot_id
        merge(boot, [])
      }
      onStatus(status)
    })
    source.addEventListener('log', (e) => {
      const entry: LogEntry = JSON.parse(e.data)
      if (entry.boot_id === boot) merge(boot, [entry])
    })
    return () => {
      active = false
      source.close()
    }
  }, [path, onStatus])
  useEffect(() => {
    if (live && view.current) view.current.scrollTop = view.current.scrollHeight
  }, [live, entries, text, level])
  const shown = entries.filter(
    (l) => (!level || l.level === level) && l.message.toLowerCase().includes(text.toLowerCase()),
  )
  return (
    <Panel>
      <div className="row">
        <h2>实时日志</h2>
        <Tag tone={state === '已连接' ? 'good' : 'warn'}>{state}</Tag>
        <Tag>密钥已脱敏</Tag>
      </div>
      <div className="row">
        <Choice
          label="日志级别"
          options={{ '': 'ALL', info: 'INFO', warn: 'WARN', error: 'ERROR' }}
          onChange={(e) => filter(e.target.value)}
        />
        <Input
          className="flex-1 min-w-32"
          type="search"
          aria-label="搜索日志"
          placeholder="搜索日志"
          onChange={(e) => search(e.target.value)}
        />
        <Btn onClick={() => scroll(!live)}>{live ? '暂停滚动' : '恢复滚动'}</Btn>
        <Btn onClick={() => set([])}>清空显示</Btn>
      </div>
      <div role="log" aria-label="实时终端" className="terminal" ref={view}>
        {shown.length
          ? shown.map((l) => (
              <div key={l.seq} className={l.level}>
                <time>{date(l.timestamp)}</time> {l.level.toUpperCase()} [{l.stream}] {l.message}
              </div>
            ))
          : '暂无匹配日志'}
      </div>
    </Panel>
  )
}
export function Local({
  url,
  data,
  runner: r,
  onStatus,
}: {
  url: string
  data: Connections
  runner: Runner
  onStatus: (r: Runner) => void
}) {
  const api = useProfileApi()
  const path = url + '/runner'
  const { busy, run } = useAction()
  const [duplicate, set] = useState<{ action: string; data: Connections }>()
  const [clear, confirm] = useState(false)
  const local = r.mode === 'manage_and_run'
  const running = ['running', 'starting', 'backing_off'].includes(r.status)
  async function save(body: object) {
    const result = await api<{ runner: Runner }>(path, 'PUT', { mode: r.mode, ...body })
    onStatus(result.runner)
    toast.success('连接器设置已更新')
    void refresh()
  }
  async function control(action: string, force: boolean) {
    try {
      const result = await api<{ runner: Runner }>(
        path + '/' + action,
        'POST',
        force ? { force_duplicate: true } : {},
      )
      onStatus(result.runner)
      set(undefined)
      void refresh()
      toast.success('连接器操作已提交')
    } catch (err) {
      if (!(err instanceof ApiError) || err.code !== 'REMOTE_CONNECTOR_ACTIVE' || action === 'stop')
        throw err
      set({ action, data: (err.details as Connections) ?? data })
    }
  }
  return (
    <div className="stack">
      <Panel>
        <h2>本机连接器</h2>
        <div className="row">
          <Choice
            label="运行模式"
            options={{ ...modes, manage_and_run: '管理并在本机运行' }}
            value={r.mode}
            disabled={busy}
            onChange={(e) =>
              void run(() =>
                save({
                  mode: e.target.value,
                  ...(e.target.value === 'manage_only'
                    ? { auto_start: false, allow_duplicate_connectors: false }
                    : {}),
                }),
              )
            }
          />
          <p>{local ? '由面板管理本机 cloudflared 进程。' : '仅管理模式为默认设置，不启动本机进程。'}</p>
        </div>
        <Process runner={r} />
        {data.connections_unknown && <Notice error>{data.connections_warning}</Notice>}
        {data.active_connection_count > 0 && (
          <Notice>远端已有活跃连接器，默认不重复启动。启用高可用多副本后，新连接器也会接收流量。</Notice>
        )}
        <Check
          checked={r.auto_start}
          disabled={!local || busy}
          onChange={() => void run(() => save({ auto_start: !r.auto_start }))}
        >
          容器启动时自动运行
        </Check>
        <Check
          checked={r.allow_duplicate_connectors}
          disabled={!local || busy}
          onChange={() =>
            void run(() => save({ allow_duplicate_connectors: !r.allow_duplicate_connectors }))
          }
        >
          允许高可用多副本连接器
        </Check>
        <div className="row">
          {Object.entries({ start: '启动', stop: '停止', restart: '重启' }).map(([action, label]) => (
            <Btn
              key={action}
              primary={action === 'start'}
              disabled={busy || !local || (action === 'start' ? running : !running)}
              onClick={() => void run(() => control(action, false))}
            >
              {label}
            </Btn>
          ))}
        </div>
      </Panel>
      <Panel>
        <div className="row">
          <h2>Tunnel Token</h2>
          <Tag>
            {r.has_tunnel_token
              ? (r.token_source === 'api' ? 'API 拉取' : '手动配置') + ' · ' + r.token_mask
              : '未配置'}
          </Tag>
        </div>
        <p>连接器运行凭据以 eyJ 开头，仅用于此隧道。Cloudflare API Token 请在凭据设置中管理。</p>
        <form
          className="stack"
          onSubmit={(e) => {
            e.preventDefault()
            const form = e.currentTarget
            const token = value(new FormData(form), 'token')
            void run(async () => {
              await save({ tunnel_token: token })
              form.reset()
            })
          }}
        >
          <TextField
            name="token"
            label="手动输入 Tunnel Token"
            type="password"
            autoComplete="off"
            required
            placeholder="eyJ…"
          />
          <div className="row">
            <Btn type="submit" disabled={busy}>
              保存令牌
            </Btn>
            <Btn disabled={busy} onClick={() => void run(() => save({ fetch_token_from_cf: true }))}>
              通过 API Token 拉取 Tunnel Token
            </Btn>
            <Btn disabled={busy || !r.has_tunnel_token} onClick={() => confirm(true)}>
              清除令牌
            </Btn>
          </div>
        </form>
      </Panel>
      <Remote data={data} />
      <Logs key={path} path={path + '/logs'} onStatus={onStatus} />
      {clear && (
        <Modal title="清除 Tunnel Token" busy={busy} close={() => confirm(false)}>
          <p>清除后需要重新配置令牌才能启动连接器。</p>
          <Btn
            danger
            disabled={busy}
            onClick={() =>
              void run(async () => {
                await save({ clear_tunnel_token: true })
                confirm(false)
              })
            }
          >
            确认清除
          </Btn>
        </Modal>
      )}
      {duplicate && (
        <Modal wide title="确认启动高可用多副本" busy={busy} close={() => set(undefined)}>
          <Notice>
            远端已有活跃连接器，默认不重复启动。确认后本机会共同接收此隧道的流量，请先核对源站可达性。
          </Notice>
          <Remote data={duplicate.data} />
          <Btn danger disabled={busy} onClick={() => void run(() => control(duplicate.action, true))}>
            确认本次重复启动
          </Btn>
        </Modal>
      )}
    </div>
  )
}
