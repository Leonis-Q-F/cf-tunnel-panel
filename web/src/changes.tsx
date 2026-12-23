import { useState } from 'react'
import { toast } from 'sonner'
import { useProfileApi, ApiError, refresh, useAction, useGet } from './api'
import { Blank, Btn, Failure, Loading, Modal, Notice, Panel, TextField, date, value } from './shared'
import type { Backup, BackupPreview, Conflict, Diff, Items } from './types'

const names: Record<string, string> = {
  hostname: '公网域名',
  path: '路径',
  service: '源站地址',
  index: '规则索引',
  order: '匹配顺序',
  noTLSVerify: '跳过 HTTPS 证书校验',
  httpHostHeader: 'HTTP Host 头',
  originServerName: 'TLS SNI',
  connectTimeout: '连接超时（秒）',
  tlsTimeout: 'TLS 超时（秒）',
  keepAliveTimeout: 'Keep-Alive 超时（秒）',
  tcpKeepAlive: 'TCP Keep-Alive（秒）',
  keepAliveConnections: '最大空闲连接数',
  disableChunkedEncoding: '禁用分块传输',
  http2Origin: 'HTTP/2 回源',
  caPool: '自定义 CA 路径',
  noHappyEyeballs: '禁用 Happy Eyeballs',
  proxyType: '代理类型',
}
function flatten(input: unknown, prefix: string): Record<string, string> {
  if (input && typeof input === 'object' && !Array.isArray(input)) {
    return Object.assign(
      {},
      ...Object.entries(input).map(([key, v]) => flatten(v, prefix ? prefix + '.' + key : key)),
    )
  }
  return { [prefix]: typeof input === 'string' ? input || '空值' : JSON.stringify(input) }
}
export function Fields({ before, after }: { before: unknown; after: unknown }) {
  const a = flatten(before ?? {}, ''),
    b = flatten(after ?? {}, '')
  return [...new Set([...Object.keys(a), ...Object.keys(b)])].map(
    (k) =>
      a[k] !== b[k] && (
        <div className="diff" key={k}>
          {names[k.split('.').pop() ?? ''] || k || '内容'}
          <code className="before">
            <b>原</b>
            {a[k] ?? '未设置'}
          </code>
          <code>
            <b>新</b>
            {b[k] ?? '已移除'}
          </code>
        </div>
      ),
  )
}
export function DiffView({ diff, children }: { diff?: Diff | null; children?: React.ReactNode }) {
  if (!diff) return <p>没有可用的差异记录</p>
  return (
    <div className="stack">
      <strong>{diff.summary}</strong>
      {children ??
        diff.rule_changes?.map((c, i) => (
          <div key={i}>
            <h3>
              {c.description || c.kind} {c.hostname}
              {c.path}
            </h3>
            <Fields before={c.before} after={c.after} />
          </div>
        ))}
      <details>
        <summary>完整 JSON 差异</summary>
        <pre>
          {diff.unified_json_diff?.split('\n').map((s, i) => (
            <span key={i} className={s.startsWith('+') ? 'good' : s.startsWith('-') ? 'bad' : ''}>
              {s + '\n'}
            </span>
          ))}
        </pre>
      </details>
    </div>
  )
}
export function conflictOf(error: unknown) {
  if (error instanceof ApiError && error.code === 'CONFIG_CONFLICT')
    return (error.details ?? {}) as Conflict
  throw error
}
export function handleWriteError(error: unknown, block: (conflict: Conflict) => void) {
  if (!(error instanceof ApiError) || error.code !== 'UPSTREAM_ERROR') {
    block(conflictOf(error))
    return
  }
  const warnings = (error.details as { warnings?: unknown } | null)?.warnings
  if (
    !Array.isArray(warnings) ||
    !warnings.length ||
    !warnings.every((w) => typeof w === 'string' && w.trim())
  )
    throw error
  toast.error(error.message, { description: warnings.join(' '), duration: 10000 })
}
export function ConflictView({ data, reload }: { data: Conflict; reload: () => Promise<void> }) {
  const { run, busy } = useAction()
  return (
    <div className="stack">
      <Notice error>
        并发冲突拦截 · 配置已从 v{data.base_version} 变更为 v{data.remote_version}
        。本次写入已中止，请重新加载后再编辑。
      </Notice>
      <details open className="conflict">
        <summary>远端最新变更</summary>
        <DiffView diff={data.remote_drift_diff} />
      </details>
      <details open className="conflict">
        <summary>你的变更与远端配置对比</summary>
        <DiffView diff={data.proposed_vs_remote_diff} />
      </details>
      <Btn primary disabled={busy} onClick={() => void run(reload)}>
        重新加载远端最新配置
      </Btn>
    </div>
  )
}
const sources = { pre_update: '更新前', pre_rollback: '回滚前', manual: '手动' }
export function Backups({
  url,
  readonly,
  reload,
}: {
  url: string
  readonly: boolean
  reload: () => Promise<void>
}) {
  const api = useProfileApi()
  const path = url + '/backups'
  const q = useGet<Items<Backup>>(path)
  const [preview, set] = useState<BackupPreview>()
  const [conflict, block] = useState<Conflict>()
  const { run, busy } = useAction()
  const close = () => {
    set(undefined)
    block(undefined)
  }
  return (
    <Panel>
      <h2>备份与回滚</h2>
      <p>写入配置或回滚前自动保存当前远端配置。</p>
      <Failure error={q.error} retry={q.refetch} />
      {q.isLoading ? (
        <Loading />
      ) : !q.data?.items?.length ? (
        <Blank>暂无备份</Blank>
      ) : (
        q.data.items.map((b) => (
          <div className="row item" key={b.id}>
            <div className="grow">
              <h3>
                {b.remote_version === null ? '未初始化' : 'v' + b.remote_version} · {sources[b.source]} ·{' '}
                {b.rule_count} 条规则
              </h3>
              {b.summary}
              <p>
                {date(b.created_at)} · {b.actor}
              </p>
            </div>
            <Btn
              disabled={busy}
              onClick={() =>
                void run(async () =>
                  set(await api<BackupPreview>(path + '/' + b.id + '/preview', 'POST', {})),
                )
              }
            >
              对比差异
            </Btn>
          </div>
        ))
      )}
      {preview && (
        <Modal
          wide
          title={
            '对比当前 v' +
            preview.current_version +
            ' 与备份 ' +
            (preview.backup.remote_version === null ? '未初始化' : 'v' + preview.backup.remote_version)
          }
          close={close}
          busy={busy}
        >
          {conflict ? (
            <ConflictView
              data={conflict}
              reload={async () => {
                await reload()
                close()
              }}
            />
          ) : (
            <>
              <DiffView diff={preview.diff} />
              {!readonly && preview.can_rollback && (
                <form
                  className="stack"
                  onSubmit={(e) => {
                    e.preventDefault()
                    const f = new FormData(e.currentTarget)
                    void run(async () => {
                      try {
                        const result = await api<{ warnings: string[] }>(
                          path + '/' + preview.backup.id + '/rollback',
                          'POST',
                          {
                            base_version: preview.current_version,
                            base_config_hash: preview.current_config_hash,
                            reason: value(f, 'reason'),
                          },
                        )
                        close()
                        toast.success('已回滚并备份原配置')
                        result.warnings?.forEach((w) => toast.warning(w))
                        void refresh()
                      } catch (err) {
                        handleWriteError(err, block)
                      }
                    })
                  }}
                >
                  <Notice>回滚会将当前远端配置整体替换为此备份。</Notice>
                  <TextField label="回滚原因" name="reason" />
                  <Btn type="submit" danger disabled={busy || !preview.diff.has_changes}>
                    安全回滚
                  </Btn>
                </form>
              )}
            </>
          )}
        </Modal>
      )}
    </Panel>
  )
}
