import { Logo } from './art'
import type { ComponentProps, ReactNode } from 'react'
import { AlertCircle, Inbox, RefreshCw } from 'lucide-react'
import { Badge } from '@/components/ui/badge'
import { Dialog, DialogContent, DialogTitle, DialogDescription } from '@/components/ui/dialog'
import { Field, FieldLabel } from '@/components/ui/field'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Empty, EmptyTitle } from '@/components/ui/empty'
import { Skeleton } from '@/components/ui/skeleton'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import type { Config, Runner, Tunnel, Mode } from './types'
import { cn } from './lib/utils'
export { Input }
export function hasProbeTargets(config: Config) {
  if (config.rules.length > 0) return true
  const service = config.catch_all?.service?.trim()
  return !!service && service !== 'hello_world' && !service.startsWith('http_status:')
}
export function Btn({
  primary,
  danger,
  ...props
}: ComponentProps<typeof Button> & { primary?: boolean; danger?: boolean }) {
  return (
    <Button
      type="button"
      variant={danger ? 'destructive' : primary ? 'default' : 'outline'}
      {...props}
    />
  )
}
export function Brand() {
  return (
    <div className="brand">
      <Logo />
      <span>CF Tunnel 面板</span>
    </div>
  )
}
export function Panel({ children, className, ...props }: ComponentProps<'section'>) {
  return (
    <section className={cn('panel', className)} {...props}>
      {children}
    </section>
  )
}
export function Modal({
  title,
  description,
  children,
  close,
  wide,
  busy,
}: {
  title: string
  description?: string
  children: ReactNode
  close: () => void
  wide?: boolean
  busy?: boolean
}) {
  return (
    <Dialog
      open
      onOpenChange={(v) => {
        if (!v && !busy) close()
      }}
    >
      <DialogContent
        className={cn('modal', wide && 'wide')}
        showCloseButton={!busy}
        onInteractOutside={(e) => e.preventDefault()}
      >
        <DialogTitle>{title}</DialogTitle>
        <DialogDescription className={description ? '' : 'sr-only'}>
          {description || title}
        </DialogDescription>
        {children}
      </DialogContent>
    </Dialog>
  )
}
export function TextField({ label, ...props }: ComponentProps<typeof Input> & { label: string }) {
  return (
    <Field>
      <FieldLabel className="flex-col items-stretch">
        {label}
        <Input {...props} />
      </FieldLabel>
    </Field>
  )
}
export function Choice({
  label,
  options,
  ...props
}: ComponentProps<'select'> & { label: string; options: Record<string, string> }) {
  return (
    <select aria-label={label} {...props}>
      {Object.entries(options).map(([key, name]) => (
        <option key={key} value={key}>
          {name}
        </option>
      ))}
    </select>
  )
}
export function Check({ children, ...props }: ComponentProps<'input'>) {
  return (
    <label className="row cursor-pointer">
      <input type="checkbox" {...props} />
      {children}
    </label>
  )
}
export function Notice({ children, error }: { children: ReactNode; error?: boolean }) {
  return children ? (
    <Alert className={error ? 'bad' : 'warn'}>
      <AlertCircle />
      <AlertDescription>{children}</AlertDescription>
    </Alert>
  ) : null
}
export function Blank({ children }: { children: ReactNode }) {
  return (
    <Empty>
      <Inbox className="text-muted-foreground" />
      <EmptyTitle>{children}</EmptyTitle>
    </Empty>
  )
}
export function Loading() {
  return (
    <div role="status">
      <span className="sr-only">加载中</span>
      <Skeleton className="h-28" />
    </div>
  )
}
export function Failure({ error, retry }: { error: Error | null; retry: () => unknown }) {
  return error ? (
    <Notice error>
      <div className="row">
        {error.message}
        <Btn size="sm" onClick={() => retry()}>
          <RefreshCw />
          重试
        </Btn>
      </div>
    </Notice>
  ) : null
}
export type Tone = 'good' | 'warn' | 'bad' | 'neutral'
export function Tag({ children, tone = 'neutral' }: { children: ReactNode; tone?: Tone }) {
  return (
    <Badge variant="secondary" className={cn('tag', tone)}>
      {children}
    </Badge>
  )
}
export const health = {
  healthy: '在线',
  degraded: '降级',
  down: '离线',
  inactive: '未激活',
  unknown: '未知',
}
export const modes: Record<Mode, string> = { manage_only: '仅管理', manage_and_run: '本机运行' }
export const sources: Partial<Record<Tunnel['config_src'], string>> = {
  cloudflare: '远程托管',
  local: '本地配置只读',
}
export function displaySource(t: Tunnel) {
  return !t.config_src && t.remote_config ? 'cloudflare' : t.config_src
}
export function sourceLabel(t: Tunnel) {
  if (displaySource(t) === 'cloudflare' && t.config_src !== 'cloudflare') return '远程托管（只读）'
  return sources[t.config_src] ?? '来源未知'
}
export const tones: Record<Tunnel['status'], Tone> = {
  healthy: 'good',
  degraded: 'warn',
  down: 'bad',
  inactive: 'neutral',
  unknown: 'neutral',
}
export function Health({ status }: { status: Tunnel['status'] }) {
  return <Tag tone={tones[status]}>{health[status] || status}</Tag>
}
const runnerStates = {
  running: '运行中',
  starting: '启动中',
  backing_off: '等待重试',
  error: '运行错误',
  stopped: '已停止',
  skipped_remote_active: '已跳过重复启动',
}
export function RunnerTag({ runner }: { runner: Runner }) {
  const s = runner.status
  return (
    <Tag tone={s === 'running' ? 'good' : s === 'error' ? 'bad' : s === 'stopped' ? 'neutral' : 'warn'}>
      本机 · {runnerStates[s] ?? '未启动'}
    </Tag>
  )
}
export function date(value: string) {
  return value && !value.startsWith('0001')
    ? new Date(value).toLocaleString('zh-CN', { hour12: false })
    : '—'
}
export function Json({ value }: { value: unknown }) {
  return <pre>{JSON.stringify(value, null, 2)}</pre>
}
export function rawValue(form: FormData, key: string) {
  return String(form.get(key) ?? '')
}
export function value(form: FormData, key: string) {
  return rawValue(form, key).trim()
}
export function TokenNote() {
  return (
    <p>
      Cloudflare API Token 用于管理账号、域名、隧道配置和 DNS。Tunnel Token 仅供 cloudflared
      连接指定隧道，请在隧道详情的「本机连接器」中配置。
    </p>
  )
}
