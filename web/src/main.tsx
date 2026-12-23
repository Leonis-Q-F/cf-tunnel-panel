import { useEffect, useState, lazy, Suspense } from 'react'
import { createRoot } from 'react-dom/client'
import {
  BrowserRouter,
  NavLink,
  Navigate,
  Routes,
  Route,
  useNavigate,
  useLocation,
} from 'react-router-dom'
import { QueryClientProvider } from '@tanstack/react-query'
import { Toaster } from 'sonner'
import {
  ChevronsUpDown,
  House,
  Network,
  ShieldCheck,
  PanelLeft,
  Sun,
  Moon,
  Plus,
  LogOut,
  UserRound,
} from 'lucide-react'
import {
  DropdownMenu,
  DropdownMenuTrigger,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuGroup,
} from '@/components/ui/dropdown-menu'
import { ProfileScope, api, client, clearSession, encode, profilesPath, useAction, useGet } from './api'
import { Brand, Btn, Choice, Failure, Loading, Modal, Notice, health, tones } from './shared'
import { AuthForm } from './auth'
import { Dashboard, CreateTunnel, listStatus } from './dashboard'
import type { Auth, Account, Items, Profile, TunnelList, Zone } from './types'
import './style.css'
const Settings = lazy(() => import('./settings'))
const TunnelDetail = lazy(() => import('./detail'))
const system = matchMedia('(prefers-color-scheme: dark)')
function App() {
  const [dark, setDark] = useState(() =>
    localStorage.theme ? localStorage.theme === 'dark' : system.matches,
  )
  useEffect(() => {
    document.documentElement.classList.toggle('dark', dark)
  }, [dark])
  useEffect(() => {
    function sync() {
      if (!localStorage.theme) setDark(system.matches)
    }
    system.addEventListener('change', sync)
    return () => system.removeEventListener('change', sync)
  }, [])
  const auth = useGet<Auth>('/auth/status')
  const status = auth.data
  useEffect(() => {
    if (status && !status.authenticated)
      client.removeQueries({ predicate: (q) => q.queryKey[0] !== '/auth/status' })
  }, [status])
  const path = status?.initialized ? '/login' : '/setup'
  const theme = (
    <Btn
      variant="ghost"
      size="icon"
      title={dark ? '切换浅色模式' : '切换深色模式'}
      onClick={() => {
        localStorage.theme = dark ? 'light' : 'dark'
        setDark(!dark)
      }}
    >
      {dark ? <Sun /> : <Moon />}
    </Btn>
  )
  if (!status)
    return (
      <main className="auth">
        {auth.error ? <Failure error={auth.error} retry={auth.refetch} /> : <Loading />}
      </main>
    )
  return (
    <>
      <Toaster
        richColors
        theme={dark ? 'dark' : 'light'}
        position="bottom-center"
        duration={2800}
        visibleToasts={2}
      />
      {status.authenticated ? (
        <Workspace username={status.username} theme={theme} />
      ) : (
        <>
          <div className="absolute top-3 right-3">{theme}</div>
          <Routes>
            <Route path={path} element={<AuthForm key={path} status={status} />} />
            <Route path="*" element={<Navigate to={path} replace />} />
          </Routes>
        </>
      )}
    </>
  )
}
function Workspace({ username, theme }: { username: string; theme: React.ReactNode }) {
  const nav = useNavigate()
  const location = useLocation()
  const [collapsed, collapse] = useState(false)
  const [mobile, menu] = useState(false)
  const [create, creating] = useState<{ profileId: string; base: string }>()
  const { run, busy } = useAction()
  const profiles = useGet<Items<Profile>>(profilesPath)
  const profile = profiles.data?.items?.find((p) => p.is_active)
  const id = profile?.id ?? ''
  const profileKey = profile ? `${profile.id}:${profile.updated_at}` : ''
  const accounts = useGet<Items<Account> & { fallback_account_id: string; warning: string }>(
    id ? '/cloudflare/accounts' : '',
    profileKey,
  )
  const choices = [...(accounts.data?.items ?? [])]
  const fallback = accounts.data?.fallback_account_id
  if (fallback && !choices.some((a) => a.id === fallback)) choices.push({ id: fallback, name: fallback })
  const [selection, select] = useState<Record<string, string>>({})
  const account =
    [
      selection[profileKey],
      localStorage.getItem('account.' + id),
      profile?.default_account_id,
      fallback,
    ].find((value) => value && choices.some((a) => a.id === value)) ??
    choices[0]?.id ??
    ''
  const base = account ? '/accounts/' + encode(account) + '/tunnels' : ''
  const tunnels = useGet<TunnelList>(base, profileKey)
  const zones = useGet<Items<Zone> & { warning: string; complete: boolean }>(
    account ? '/cloudflare/zones?account_id=' + encode(account) : '',
    profileKey,
  )
  useEffect(() => {
    if (location.pathname === '/tunnels' && base)
      void client.refetchQueries(
        { queryKey: [base, profileKey], stale: true, type: 'active' },
        { cancelRefetch: false },
      )
  }, [base, profileKey, location.pathname])
  const status = listStatus(profiles, accounts, tunnels, !!profile, !!base)
  const items = tunnels.data?.items ?? []
  const switcher = (
    <Choice
      label="切换 Cloudflare 账号"
      value={account}
      disabled={!account}
      options={
        account
          ? Object.fromEntries(choices.map((a) => [a.id, a.name || a.id]))
          : { '': accounts.isLoading ? '读取账号中…' : '未选择账号' }
      }
      onChange={(e) => {
        const next = e.target.value
        localStorage.setItem('account.' + id, next)
        select({ ...selection, [profileKey]: next })
        menu(false)
        nav('/tunnels')
      }}
    />
  )
  const openCreate = () => {
    menu(false)
    creating({ profileId: id, base })
  }
  const sidebar = (
    <nav className="sidebar" aria-label="管理导航">
      <p>Cloudflare 账号</p>
      {switcher}
      <NavLink to="/" onClick={() => menu(false)}>
        <House />
        概览
      </NavLink>
      <NavLink end to="/tunnels" onClick={() => menu(false)}>
        <Network />
        隧道管理
      </NavLink>
      <NavLink to="/settings" onClick={() => menu(false)}>
        <ShieldCheck />
        凭据与安全设置
      </NavLink>
      <p>我的隧道</p>
      {status ? (
        <div className="list-status" role="status">
          {status.message}
          {status.retry && (
            <Btn size="sm" variant="ghost" onClick={() => status.retry?.()}>
              重试
            </Btn>
          )}
        </div>
      ) : (
        !items.length && (
          <div className="list-status">
            {tunnels.data?.list_complete === false ? '列表读取不完整' : '暂无隧道'}
          </div>
        )
      )}
      {items.map((t) => (
        <NavLink to={'/tunnels/' + encode(t.id)} key={t.id} onClick={() => menu(false)}>
          <Network />
          <span className="truncate">{t.name}</span>
          <i aria-label={health[t.status]} className={'dot ml-auto ' + tones[t.status]} />
        </NavLink>
      ))}
      <Btn disabled={!account} variant="ghost" onClick={openCreate}>
        <Plus />
        新建隧道
      </Btn>
    </nav>
  )
  const pending = profiles.isLoading || accounts.isLoading
  return (
    <>
      <header className="bar">
        <Btn
          size="icon"
          variant="ghost"
          title="切换导航"
          onClick={() => (matchMedia('(min-width:1040px)').matches ? collapse(!collapsed) : menu(true))}
        >
          <PanelLeft />
        </Btn>
        <Brand />
        <span className="crumb">
          /{' '}
          {location.pathname === '/'
            ? '概览'
            : location.pathname === '/settings'
              ? '凭据与安全设置'
              : '隧道管理'}
        </span>
        <div className="grow" />
        <div className="account">{switcher}</div>
        {theme}
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Btn variant="ghost" aria-label="操作员菜单">
              <UserRound />
              <span className="operator">{username}</span>
              <ChevronsUpDown />
            </Btn>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end">
            <DropdownMenuGroup>
              <DropdownMenuItem onSelect={() => nav('/settings')}>
                <ShieldCheck />
                凭据与安全设置
              </DropdownMenuItem>
              <DropdownMenuItem
                disabled={busy}
                onSelect={() =>
                  void run(async () => {
                    await api('/auth/logout', 'POST', {})
                    clearSession()
                  })
                }
              >
                <LogOut />
                退出登录
              </DropdownMenuItem>
            </DropdownMenuGroup>
          </DropdownMenuContent>
        </DropdownMenu>
      </header>
      {mobile && (
        <Modal close={() => menu(false)} title="导航">
          {sidebar}
        </Modal>
      )}
      <div className={collapsed ? 'layout collapsed' : 'layout'}>
        <aside>{sidebar}</aside>
        <main>
          {location.pathname === '/settings' && (
            <Failure error={profiles.error} retry={profiles.refetch} />
          )}
          <Failure error={zones.error} retry={zones.refetch} />
          <Notice>{[accounts.data?.warning, zones.data?.warning].filter(Boolean).join(' ')}</Notice>
          <Suspense fallback={<Loading />}>
            <ProfileScope.Provider value={profileKey}>
              <Routes>
                <Route path="/settings" element={<Settings profiles={profiles.data?.items ?? []} />} />
                {['/', '/tunnels'].map((path) => (
                  <Route
                    key={path}
                    path={path}
                    element={
                      <Dashboard
                        key={profileKey + base}
                        statusInfo={status}
                        account={choices.find((a) => a.id === account)}
                        multiple={choices.length > 1}
                        tunnels={tunnels}
                        overview={path === '/'}
                        items={items}
                        base={base}
                        reliable={!!tunnels.data}
                        profile={profile}
                        create={openCreate}
                        loading={tunnels.isLoading}
                        accountCount={accounts.data?.items?.length}
                        zoneCount={zones.data?.items?.length}
                        authorized={
                          !!accounts.data?.items?.length || !!tunnels.data || !!zones.data?.items?.length
                        }
                      />
                    }
                  />
                ))}
                <Route
                  path="/tunnels/:tunnelId"
                  element={
                    pending ? (
                      <Loading />
                    ) : base ? (
                      <TunnelDetail
                        key={profileKey + base + location.pathname}
                        base={base}
                        profileKey={profileKey}
                        tunnels={items}
                        zones={zones.data?.items ?? []}
                      />
                    ) : (
                      <Navigate to="/tunnels" replace />
                    )
                  }
                />
                <Route path="*" element={<Navigate to="/" replace />} />
              </Routes>
            </ProfileScope.Provider>
          </Suspense>
        </main>
      </div>
      {create && <CreateTunnel {...create} close={() => creating(undefined)} />}
    </>
  )
}
createRoot(document.getElementById('root')!).render(
  <QueryClientProvider client={client}>
    <BrowserRouter>
      <App />
    </BrowserRouter>
  </QueryClientProvider>,
)
