import { useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { Dialog, DialogContent, DialogDescription, DialogTitle } from '@/components/ui/dialog'
import { ApiError, client, markFresh, refresh, useAction, useProfileApi } from './api'
import { Btn, Choice, Notice, Switch, TextField, rawValue, value } from './shared'
import { ConflictView, DiffView, Fields, conflictOf, handleWriteError } from './changes'
import { DNSConflictBody, matchZone } from './dns'
import { OriginFields, originPatch } from './origin'
import type { Config, Conflict, Detail, DNSResult, Operation, Preview, Rule, Zone } from './types'

export type Target = 'add' | 'fallback' | Rule | { direct: Operation }
type Props = {
  config: Config
  target: Target
  url: string
  profileKey: string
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
      return <p>仅调整规则匹配优先级顺序。</p>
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
export function Editor({ config, target, url, profileKey, zones, failed, close, reload }: Props) {
  const api = useProfileApi()
  const direct = typeof target === 'object' && 'direct' in target ? target.direct : undefined
  const rule = typeof target === 'object' && 'index' in target ? target : undefined
  const fallback = target === 'fallback'
  const original = fallback ? config.catch_all : rule
  const [validation, setValidation] = useState('')
  const [zone, setZone] = useState('')
  const [host, setHost] = useState(rule?.hostname ?? '')
  const [autoDNS, setAutoDNS] = useState(true)
  const service = original?.service ?? ''
  const scheme = service ? (Object.keys(protocols).find((p) => service.startsWith(p)) ?? '') : 'http://'
  const [review, setReview] = useState<{ operation: Operation; preview: Preview; hostname: string }>()
  const [conflict, block] = useState<Conflict>()
  const [dnsConflict, setDnsConflict] = useState<DNSResult>()
  const { run, busy } = useAction()
  const panel = useRef<HTMLDivElement>(null)

  const resolvedHost = (
    zone ? [host.trim() === '@' ? '' : host.trim(), zone].filter(Boolean).join('.') : host
  ).trim()
  const matchedZone = matchZone(resolvedHost, zones)

  const body = (operation: Operation, summary: string) => ({
    base_snapshot_id: config.base_snapshot_id,
    base_version: config.version,
    base_config_hash: config.config_hash,
    operation,
    summary,
  })
  async function preview(operation: Operation, hostname = '') {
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
      setReview({ operation, preview: data, hostname })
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
  }, [review, conflict, dnsConflict])
  function edit(f: FormData): Operation {
    const nextService = value(f, 'scheme') + rawValue(f, 'address')
    const patch = {
      ...(nextService === service ? {} : { service: nextService.trim() }),
      ...originPatch(f, original?.origin_request),
    }
    if (fallback) return { kind: 'update_catch_all', catch_all: patch }
    const insert_at = Number(value(f, 'position'))
    const path = rawValue(f, 'path')
    const data = {
      ...patch,
      ...(resolvedHost === rule?.hostname ? {} : { hostname: resolvedHost }),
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
    if (dnsConflict) return 'DNS 记录冲突'
    if (conflict) return '配置版本冲突'
    if (review || direct) return '确认变更'
    if (fallback) return '编辑兜底规则'
    return rule ? '编辑转发规则' : '新增转发规则'
  }
  const op = review?.operation
  const shouldConfigureDNS =
    !fallback &&
    autoDNS &&
    !!review?.hostname &&
    (op?.kind === 'add_rule' || op?.kind === 'update_rule')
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
            {config.version === null ? '配置待初始化' : '当前版本 v' + config.version}
          </DialogDescription>
        </header>
        {!direct && (
          <form
            hidden={!!review || !!conflict || !!dnsConflict}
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
                  return setValidation('已存在相同域名和路径的规则。')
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
              const targetHost = 'rule' in op ? (op.rule.hostname ?? rule?.hostname ?? '') : ''
              void run(() => preview(op, targetHost))
            }}
            onInvalid={(e) => {
              const more = (e.target as HTMLElement).closest('details')
              if (more) more.open = true
            }}
          >
            <div className="inside stack">
              {original && JSON.stringify(original).includes('[REDACTED]') && (
                <Notice>部分敏感字段已隐藏，保持未修改将沿用原有配置。</Notice>
              )}
              {failed && <Notice>最近一次源站检测异常，请确认目标地址与端口可达。</Notice>}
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
                  <Switch
                    checked={autoDNS}
                    onChange={setAutoDNS}
                    label="自动配置 DNS"
                    description={
                      !autoDNS
                        ? '仅更新转发规则，不修改 Cloudflare DNS 记录。'
                        : !resolvedHost
                          ? '保存规则时自动为该域名创建代理 CNAME。'
                          : matchedZone
                            ? `保存后自动在 ${matchedZone.name} 下创建代理 CNAME。`
                            : zones.length > 0
                              ? '当前域名不在已授权域名区中，保存时仅尝试核对。'
                              : '保存规则时自动核对并创建代理 CNAME。'
                    }
                  />
                  <TextField
                    label="路径（可选）"
                    name="path"
                    defaultValue={rule?.path}
                    placeholder="留空匹配全部路径"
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
                <p>填写内网服务地址与端口，或选择「HTTP 状态码」返回固定响应。</p>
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
                下一步
              </Btn>
            </footer>
          </form>
        )}
        {dnsConflict ? (
          <div className="inside stack">
            <Notice>转发规则已保存到 Cloudflare，但该域名的 DNS 自动配置遇到冲突。</Notice>
            <DNSConflictBody result={dnsConflict} />
            <div className="row justify-end mt-2">
              <Btn primary onClick={close}>
                我知道了
              </Btn>
            </div>
          </div>
        ) : conflict ? (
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
                  const result = await api<{ new_config_state?: Config; warnings: string[] }>(
                    url + '/config',
                    'PUT',
                    body(review.operation, value(f, 'summary')),
                  )
                  if (result.new_config_state) {
                    client.setQueryData<Detail>([url, profileKey], (old) =>
                      old
                        ? {
                            ...old,
                            config_state: result.new_config_state!,
                            backup_count: old.backup_count + 1,
                          }
                        : old,
                    )
                  }
                  result.warnings?.forEach((w) => toast.warning(w))

                  if (shouldConfigureDNS) {
                    try {
                      const dnsRes = await api<{ created: boolean }>(url + '/dns/cname', 'POST', {
                        hostname: review.hostname,
                      })
                      toast.success(
                        dnsRes.created ? '规则已生效，DNS 代理 CNAME 已自动配置' : '规则已生效，DNS 解析已就绪',
                      )
                    } catch (dnsErr) {
                      markFresh(url + '/dns/check')
                      void client.invalidateQueries({ queryKey: [url + '/dns/check'] })
                      void client.invalidateQueries({ queryKey: [url + '/backups'] })
                      if (dnsErr instanceof ApiError && dnsErr.code === 'DNS_CONFLICT') {
                        setDnsConflict({
                          hostname: review.hostname,
                          normalized_hostname: review.hostname.toLowerCase(),
                          zone_id: '',
                          zone_name: '',
                          status: 'conflict_existing_record',
                          can_create_cname: false,
                          message: dnsErr.message,
                          records: [],
                          ...(dnsErr.details as Partial<DNSResult>),
                        })
                        return
                      }
                      toast.warning(
                        '规则已保存，但未能自动配置 DNS：' +
                          (dnsErr instanceof Error ? dnsErr.message : '请手动检查'),
                      )
                    }
                  } else {
                    toast.success('配置已保存，原配置已备份')
                  }

                  markFresh(url + '/dns/check')
                  close()
                  void client.invalidateQueries({ queryKey: [url + '/dns/check'] })
                  void client.invalidateQueries({ queryKey: [url + '/backups'] })
                  if (!result.new_config_state) void refresh()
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
                {shouldConfigureDNS
                  ? `保存前自动备份当前配置；生效后将为 ${review.hostname} 自动核对并创建代理 CNAME。`
                  : '保存前自动备份当前配置，其余规则保持不变。'}
              </div>
              <TextField label="变更摘要" name="summary" defaultValue={review.preview.diff.summary} />
            </div>
            <footer>
              <Btn disabled={busy} onClick={() => (direct ? close() : setReview(undefined))}>
                {direct ? '取消' : '返回编辑'}
              </Btn>
              <Btn primary danger={op?.kind === 'delete_rule'} disabled={busy} type="submit">
                确认并保存
              </Btn>
            </footer>
          </form>
        ) : (
          direct && (
            <div className="inside">
              {busy ? (
                '正在加载变更预览…'
              ) : (
                <Btn onClick={() => void run(() => preview(direct))}>重试</Btn>
              )}
            </div>
          )
        )}
      </DialogContent>
    </Dialog>
  )
}
