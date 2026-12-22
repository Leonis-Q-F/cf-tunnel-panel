import { useState } from 'react'
import { FieldGroup } from '@/components/ui/field'
import { api, ApiError, client, useAction } from './api'
import { Brand, Btn, Notice, Panel, TextField, value } from './shared'
import type { Auth } from './types'

export function AuthForm({ status }: { status: Auth }) {
  const setup = !status.initialized
  const [error, setError] = useState('')
  const { run, busy } = useAction()
  return (
    <main className="auth">
      <Panel className="stack">
        <Brand />
        <h1>{setup ? '初始化管理面板' : '登录管理面板'}</h1>
        <p>{setup ? '首次使用，请创建管理员账号。' : '使用本机面板的管理员账号登录。'}</p>
        <form
          onSubmit={(e) => {
            e.preventDefault()
            const form = new FormData(e.currentTarget)
            const password = form.get('password')
            if (setup && password !== form.get('confirm')) return setError('两次输入的密码不一致。')
            setError('')
            void run(async () => {
              try {
                await api(setup ? '/auth/setup' : '/auth/login', 'POST', {
                  username: value(form, 'username'),
                  password,
                  setup_token:
                    setup && status.requires_setup_token ? value(form, 'setup_token') : undefined,
                })
                await client.invalidateQueries({ queryKey: ['/auth/status'] })
              } catch (err) {
                if (err instanceof ApiError && err.code === 'ALREADY_INITIALIZED')
                  await client.invalidateQueries({ queryKey: ['/auth/status'] })
                setError(err instanceof Error ? err.message : '无法连接到管理面板')
              }
            })
          }}
        >
          <FieldGroup>
            <TextField label="用户名" name="username" required autoComplete="username" />
            <TextField
              label="密码"
              name="password"
              type="password"
              required
              autoComplete={setup ? 'new-password' : 'current-password'}
            />
            {setup && (
              <TextField
                label="确认密码"
                name="confirm"
                type="password"
                required
                autoComplete="new-password"
              />
            )}
            {setup && status.requires_setup_token && (
              <>
                <TextField
                  label="一次性初始化令牌"
                  name="setup_token"
                  type="password"
                  required
                  autoComplete="off"
                />
                <p>
                  请从 <code>docker logs 容器名</code> 的输出或 <code>${'{DATA_DIR}'}/setup.token</code>{' '}
                  读取令牌。
                </p>
              </>
            )}
            <Notice error>{error}</Notice>
            <Btn type="submit" primary disabled={busy}>
              {busy ? '正在提交…' : setup ? '创建管理员' : '登录'}
            </Btn>
          </FieldGroup>
        </form>
      </Panel>
    </main>
  )
}
