import { useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { Dialog, DialogContent, DialogDescription, DialogTitle } from '@/components/ui/dialog'
import { useProfileApi, refresh, useAction } from './api'
import { Btn, Choice, Json, Notice, Tag, TextField, rawValue, value } from './shared'
import { ConflictView, DiffView, Fields, conflictOf, handleWriteError } from './changes'
import { OriginFields, originPatch } from './origin'
import type { Config, Conflict, Operation, Preview, Rule, Zone } from './types'

export type Target = 'add' | 'fallback' | Rule | { direct: Operation }
type Props = {
  config: Config
  target: Target
  url: string
  zones: Zone[]
  failed: boolean
  close: () => void
  reload: () => Promise<void>
}
const protocols = {
  'http://': 'HTTP',
  'https://': 'HTTPS',
  'tcp://': 'TCP',
  'ssh://': 'SSH',
  'rdp://': 'RDP',
  'smb://': 'SMB',
  'http_status:': 'HTTP 状态码',
  '': '自定义',
}
function validHost(name: string, publicName: boolean) {
  if (!name || /[\s/:@%?#\\*]/.test(name)) return false
  try {
    const ascii = new URL('http://' + name).hostname.replace(/\.$/, '')
    return (
      ascii.length <= 253 &&
      (!publicName || ascii.includes('.')) &&
      ascii.split('.').every((label) => /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/i.test(label))
    )
  } catch {
    return false
  }
}
function validService(service: string) {
  if (!/^https?:/i.test(service)) return true
  const authority = /^https?:\/\/([^/?#]+)/i.exec(service)?.[1]
  if (!authority || authority.endsWith(':') || /[\s\\]/.test(authority)) return false
  try {
    const u = new URL(service)
    return u.port !== '0' && (u.hostname.startsWith('[') || validHost(u.hostname, false))
  } catch {
    return false
  }
}
function Position({ operation, config }: { operation: Operation; config: Config }) {
  if (!('insert_at' in operation || operation.kind === 'reorder_rules')) return null
  const before =
    operation.kind === 'reorder_rules'
      ? config.rules.map((r) => r.index + 1).join(' → ')
      : operation.kind === 'update_rule'
        ? operation.index + 1
        : '无'
  const after =
    operation.kind === 'reorder_rules'
      ? operation.order.map((i) => i + 1).join(' → ')
      : (operation.insert_at ?? 0) + 1
  return before === after ? null : (
    <div className="diff">
      匹配顺序
      <code className="before">
        <b>原</b>
        {before}
      </code>
      <code>
        <b>新</b>
        {after}
      </code>
    </div>
  )
}
function RuleChanges({ operation, preview }: { operation: Operation; preview: Preview }) {
  const before = preview.remote_config_redacted?.ingress ?? []
  const after = preview.proposed_config_redacted?.ingress ?? []
  switch (operation.kind) {
    case 'reorder_rules':
      return <p>仅调整匹配顺序。列表中的编号对应原配置中的位置。</p>
    case 'initialize_empty':
      return <Fields before={null} after={after.at(-1)} />
    case 'update_catch_all':
      return <Fields before={before.at(-1)} after={after.at(-1)} />
    case 'add_rule':
      return <Fields before={null} after={after[operation.insert_at]} />
    case 'delete_rule':
      return <Fields before={before[operation.index]} after={null} />
    case 'update_rule':
      return (
        <Fields before={before[operation.index]} after={after[operation.insert_at ?? operation.index]} />
      )
  }
}
export function Editor({ config, target, url, zones, failed, close, reload }: Props) {
  const api = useProfileApi()
  const direct = typeof target === 'object' && 'direct' in target ? target.direct : undefined
  const rule = typeof target === 'object' && 'index' in target ? target : undefined
  const fallback = target === 'fallback'
  const original = fallback ? config.catch_all : rule
  const [validation, setValidation] = useState('')
  const [zone, setZone] = useState('')
  const [host, setHost] = useState(rule?.hostname ?? '')
  const service = original?.service ?? ''
  const scheme = service ? (Object.keys(protocols).find((p) => service.startsWith(p)) ?? '') : 'http://'
  const [review, setReview] = useState<{ operation: Operation; preview: Preview }>()
  const [conflict, block] = useState<Conflict>()
  const { run, busy } = useAction()
  const panel = useRef<HTMLDivElement>(null)
  const body = (operation: Operation, summary: string) => ({
    base_snapshot_id: config.base_snapshot_id,
    base_version: config.version,
    base_config_hash: config.config_hash,
    operation,
    summary,
  })
  async function preview(operation: Operation) {
    try {
      const data = await api<Preview>(url + '/config/preview', 'POST', body(operation, ''))
      if (data.conflict) {
        block({ ...data, proposed_vs_remote_diff: data.proposed_vs_remote_diff ?? data.diff })
        return
      }
      if (!data.diff.has_changes) {
        toast.info('配置没有变化')
        return
      }
      setReview({ operation, preview: data })
    } catch (err) {
      block(conflictOf(err))
    }
  }
  const initial = useRef(() => direct && void run(() => preview(direct)))
  useEffect(() => {
    initial.current()
  }, [])
  useEffect(() => {
    panel.current?.scrollTo(0, 0)
  }, [review, conflict])
  function edit(f: FormData): Operation {
    const nextService = value(f, 'scheme') + rawValue(f, 'address')
    const patch = {
      ...(nextService === service ? {} : { service: nextService.trim() }),
      ...originPatch(f, original?.origin_request),
    }
    if (fallback) return { kind: 'update_catch_all', catch_all: patch }
    const hostname = zone
      ? [host.trim() === '@' ? '' : host.trim(), zone].filter(Boolean).join('.')
      : host
    const insert_at = Number(value(f, 'position'))
    const path = rawValue(f, 'path')
    const data = {
      ...patch,
      ...(hostname === rule?.hostname ? {} : { hostname: hostname.trim() }),
      ...(path === (rule?.path ?? '') ? {} : { path }),
    }
    return rule
      ? {
          kind: 'update_rule',
          rule: data,
          index: rule.index,
          ...(insert_at === rule.index ? {} : { insert_at }),
        }
      : { kind: 'add_rule', rule: data, insert_at }
  }
  function title() {
    if (conflict) return '并发冲突拦截'
    if (review || direct) return '核对变更'
    if (fallback) return '编辑兜底规则'
    return rule ? '编辑规则' : '新增规则'
  }
  const op = review?.operation
  const dns = op && (('rule' in op && op.rule.hostname !== undefined) || op.kind === 'delete_rule')
  return (
    <Dialog
      open
      onOpenChange={(v) => {
        if (!v && !busy) close()
      }}
    >
      <DialogContent
        className="drawer"
        ref={panel}
        onInteractOutside={(e) => e.preventDefault()}
        showCloseButton={!busy}
      >
        <header>
          <DialogTitle>{title()}</DialogTitle>
          <DialogDescription>
            远程托管配置 · {config.version === null ? '未初始化' : 'v' + config.version}
          </DialogDescription>
        </header>
        {!direct && (
          <form
            hidden={!!review || !!conflict}
            onSubmit={(e) => {
              e.preventDefault()
              const f = new FormData(e.currentTarget)
              const op = edit(f)
              setValidation('')
              if ('rule' in op) {
                const hostname = op.rule.hostname ?? rule?.hostname ?? ''
                const path = op.rule.path ?? rule?.path ?? ''
                if (op.rule.hostname !== undefined && !validHost(hostname.replace(/^[*][.]/, ''), true))
                  return setValidation('请输入完整域名或通配符域名，例如 *.example.com。')
                if (
                  config.rules.some(
                    (r) =>
                      r.index !== rule?.index &&
                      r.hostname.toLowerCase() === hostname.toLowerCase() &&
                      r.path === path,
                  )
                )
                  return setValidation('已有相同域名和路径的规则。')
              }
              const changed =
                'rule' in op
                  ? op.rule.service
                  : op.kind === 'update_catch_all'
                    ? op.catch_all.service
                    : undefined
              if (changed !== undefined) {
                if (!validService(changed))
                  return setValidation('请输入有效的 HTTP 或 HTTPS 主机和端口（1–65535）。')
                const address = value(f, 'address')
                if (!address || (value(f, 'scheme') && address.includes('://')))
                  return setValidation('请在左侧选择协议，并在右侧填写地址。')
                if (value(f, 'scheme') === 'http_status:' && !/^[1-5][0-9]{2}$/.test(address))
                  return setValidation('请填写有效的 HTTP 状态码。')
              }
              void run(() => preview(op))
            }}
            onInvalid={(e) => {
              const more = (e.target as HTMLElement).closest('details')
              if (more) more.open = true
            }}
          >
            <div className="inside stack">
              {original && JSON.stringify(original).includes('[REDACTED]') && (
                <Notice>部分字段已脱敏，保持未修改将保留远端原始值。替换时请填写完整内容。</Notice>
              )}
              {failed && (
                <Notice>本机源站探测异常，请检查地址和端口。隧道在线状态与源站探测结果相互独立。</Notice>
              )}
              {!fallback && (
                <>
                  {zones.length > 0 && (
                    <Choice
                      label="授权域名"
                      options={{
                        '': '手动输入完整域名',
                        ...Object.fromEntries(zones.map((z) => [z.name, '使用 ' + z.name])),
                      }}
                      value={zone}
                      onChange={(e) => {
                        const next = e.target.value
                        const full = [host, zone].filter(Boolean).join('.')
                        setZone(next)
                        setHost(
                          !next
                            ? full
                            : full.endsWith('.' + next)
                              ? full.slice(0, -next.length - 1)
                              : '',
                        )
                      }}
                    />
                  )}
                  <TextField
                    label={zone ? '子域名（.' + zone + '，留空为根域名）' : '公网域名'}
                    required={!zone && !rule?.path}
                    placeholder={zone ? 'app 或 *' : 'app.example.com 或 *.example.com'}
                    value={host}
                    maxLength={253}
                    onChange={(e) => setHost(e.target.value)}
                  />
                  <TextField
                    label="路径（可选）"
                    name="path"
                    defaultValue={rule?.path}
                    placeholder="留空匹配该域名的全部路径"
                  />
                </>
              )}
              <div>
                <div className="row flex-nowrap">
                  <Choice label="源站协议" name="scheme" defaultValue={scheme} options={protocols} />
                  <div className="grow">
                    <TextField
                      label="源站地址"
                      name="address"
                      required
                      defaultValue={service.slice(scheme.length)}
                      placeholder="192.168.1.20:8080"
                    />
                  </div>
                </div>
                <p>输入连接器可访问的主机和端口。返回固定状态码可选择 HTTP 状态码并填写 404。</p>
              </div>
              <details>
                <summary>高级设置</summary>
                <div className="stack">
                  {!fallback && (
                    <label className="field">
                      匹配顺序
                      <Choice
                        label="匹配顺序"
                        name="position"
                        defaultValue={rule?.index ?? config.rules.length}
                        options={Object.fromEntries(
                          Array.from({ length: config.rules.length + (rule ? 0 : 1) }, (_, i) => [
                            i,
                            '第 ' + (i + 1) + ' 条',
                          ]),
                        )}
                      />
                    </label>
                  )}
                  <OriginFields origin={original?.origin_request} probe={false} />
                </div>
              </details>
              {original && (
                <details>
                  <summary>
                    保留的未知字段 <Tag>只读</Tag>
                  </summary>
                  <Json
                    value={{
                      unknown_fields: original.unknown_fields,
                      originRequest: original.origin_request?.unknown_fields,
                      raw_duration_warnings: original.origin_request?.raw_duration_warnings,
                      top_level: config.top_level_unknown_fields,
                    }}
                  />
                </details>
              )}
              <Notice>{original?.origin_request?.raw_duration_warnings?.join(' ')}</Notice>
              <Notice error>{validation}</Notice>
            </div>
            <footer>
              {rule && (
                <Btn
                  variant="ghost"
                  className="mr-auto"
                  disabled={busy}
                  onClick={() => void run(() => preview({ kind: 'delete_rule', index: rule.index }))}
                >
                  删除规则
                </Btn>
              )}
              <Btn onClick={close} disabled={busy}>
                取消
              </Btn>
              <Btn primary type="submit" disabled={busy}>
                预览变更
              </Btn>
            </footer>
          </form>
        )}
        {conflict ? (
          <div className="inside">
            <ConflictView
              data={conflict}
              reload={async () => {
                await reload()
                close()
              }}
            />
          </div>
        ) : review ? (
          <form
            onSubmit={(e) => {
              e.preventDefault()
              const f = new FormData(e.currentTarget)
              void run(async () => {
                try {
                  const result = await api<{ warnings: string[] }>(
                    url + '/config',
                    'PUT',
                    body(review.operation, value(f, 'summary')),
                  )
                  toast.success('配置已更新，原配置已备份')
                  result.warnings?.forEach((w) => toast.warning(w))
                  close()
                  void refresh()
                } catch (err) {
                  handleWriteError(err, block)
                }
              })
            }}
          >
            <div className="inside stack">
              <Notice>{review.preview.warnings?.join(' ')}</Notice>
              {op?.kind === 'delete_rule' && (
                <Notice error>
                  即将删除 {rule?.hostname}
                  {rule?.path} 的转发规则。
                </Notice>
              )}
              <Position operation={review.operation} config={config} />
              <DiffView diff={review.preview.diff}>
                {review.preview.proposed_config_redacted?.ingress && <RuleChanges {...review} />}
              </DiffView>
              <div className="note">
                保留其余规则及其相对顺序、未修改的高级字段和未知字段。
                {op?.kind !== 'update_catch_all' &&
                  op?.kind !== 'initialize_empty' &&
                  '兜底规则保持不变。'}
                写入前自动备份。{dns && '域名变更后，请前往 DNS 解析检查记录。'}
              </div>
              <TextField label="变更摘要" name="summary" defaultValue={review.preview.diff.summary} />
            </div>
            <footer>
              <Btn disabled={busy} onClick={() => (direct ? close() : setReview(undefined))}>
                {direct ? '取消' : '返回编辑'}
              </Btn>
              <Btn primary danger={op?.kind === 'delete_rule'} disabled={busy} type="submit">
                应用到 Cloudflare
              </Btn>
            </footer>
          </form>
        ) : (
          direct && (
            <div className="inside">
              {busy ? (
                '正在预览变更…'
              ) : (
                <Btn onClick={() => void run(() => preview(direct))}>重新预览</Btn>
              )}
            </div>
          )
        )}
      </DialogContent>
    </Dialog>
  )
}
