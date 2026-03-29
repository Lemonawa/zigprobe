import { startTransition, useEffect, useMemo, useRef, useState, type FormEvent } from 'react'
import { Terminal } from 'xterm'
import { FitAddon } from '@xterm/addon-fit'
import 'xterm/css/xterm.css'
import './App.css'
import { SnapshotClient, createEmptySnapshot, AuthError } from './data/api'
import type {
  AppStatus,
  ConsoleSnapshot,
  LiveConnectionState,
  MonitorCreateInput,
  MonitorTarget,
  RouteKey,
  TaskCreateInput,
  TaskItem,
  TerminalSession,
} from './data/types'
import { describeSchedule, formatPercent, routeLabel, scheduleCapabilityHint, statusTone } from './lib/time'
import { MetricCard, Panel, RouteSection, Sparklines, StatusPill, Tag } from './components/ui'

const routes: RouteKey[] = ['dashboard', 'agents', 'monitors', 'alerts', 'tasks', 'terminal', 'settings']

export interface ControlPlaneClient {
  load(): Promise<ConsoleSnapshot>
  refreshWithLiveFallback(previous: ConsoleSnapshot): Promise<ConsoleSnapshot>
  subscribe(listener: ((event: { type: string; payload: Record<string, unknown> }) => void) | { onEvent: (event: { type: string; payload: Record<string, unknown> }) => void; onStatus?: (state: LiveConnectionState) => void }): (() => void) | null
  createMonitor(input: MonitorCreateInput): Promise<MonitorTarget | null>
  createTask(input: TaskCreateInput): Promise<TaskItem | null>
  login?(username: string, password: string): Promise<boolean>
  logout?: () => Promise<boolean>
  openTerminalSession?(input: { agentId: string; tty?: string }): Promise<TerminalSession | null>
  closeTerminalSession?(id: string): Promise<TerminalSession | null>
  connectTerminal?(
    id: string,
    listener: {
      onData: (data: string) => void
      onSession?: (session: Record<string, unknown>) => void
      onClosed?: (payload: Record<string, unknown>) => void
      onStatus?: (state: LiveConnectionState) => void
    }
  ): {
    send(data: string): void
    resize(rows: number, cols: number): void
    close(): void
  } | null
}

interface AppProps {
  apiClient?: ControlPlaneClient
}

function App({ apiClient }: AppProps) {
  const client = useMemo(() => apiClient ?? new SnapshotClient(), [apiClient])
  const [snapshot, setSnapshot] = useState<ConsoleSnapshot>(() => createEmptySnapshot())
  const [route, setRoute] = useState<RouteKey>(resolveRoute())
  const [loading, setLoading] = useState(true)
  const [status, setStatus] = useState<AppStatus>(() => ({
    connection: 'idle',
    lastEvent: 'boot',
    lastUpdatedAt: new Date().toISOString(),
  }))
  const [sessionState, setSessionState] = useState<'loading' | 'signed-in' | 'signed-out'>('loading')
  const snapshotRef = useRef(snapshot)
  const syncSnapshot = async () => {
    try {
      setLoading(true)
      const data = await client.refreshWithLiveFallback(snapshotRef.current)
      setSnapshot(data)
      setLoading(false)
      setStatus((current) => ({
        ...current,
        lastUpdatedAt: data.updatedAt,
      }))
    } catch (e) {
      if (e instanceof AuthError) {
        setSessionState('signed-out')
      }
    }
  }

  useEffect(() => {
    const onHashChange = () => setRoute(resolveRoute())
    window.addEventListener('hashchange', onHashChange)
    if (!window.location.hash) window.location.hash = '#/dashboard'
    return () => window.removeEventListener('hashchange', onHashChange)
  }, [])

  useEffect(() => {
    snapshotRef.current = snapshot
  }, [snapshot])

  useEffect(() => {
    if (sessionState === 'signed-out') {
      setSnapshot(createEmptySnapshot())
      setLoading(false)
      setStatus({
        connection: 'offline',
        lastEvent: 'signed out',
        lastUpdatedAt: new Date().toISOString(),
      })
      return
    }

    let mounted = true

    const load = async () => {
      setLoading(true)
      try {
        const data = await client.load()
        if (mounted) {
          setSnapshot(data)
          setSessionState('signed-in')
          setStatus((current) => ({
            ...current,
            connection: current.connection === 'idle' ? 'offline' : current.connection,
            lastUpdatedAt: data.updatedAt,
          }))
        }
      } catch (e) {
        if (e instanceof AuthError && mounted) {
          setSessionState('signed-out')
        }
      } finally {
        if (mounted) setLoading(false)
      }
    }

    void load()

    const interval = window.setInterval(async () => {
      if (!mounted) return
      try {
        const data = await client.refreshWithLiveFallback(snapshotRef.current)
        if (mounted) setSnapshot(data)
      } catch (e) {
        if (e instanceof AuthError && mounted) {
          setSessionState('signed-out')
        }
      }
    }, 15_000)

    return () => {
      mounted = false
      window.clearInterval(interval)
    }
  }, [client, sessionState])

  useEffect(() => {
    if (sessionState !== 'signed-in') return

    const unsubscribe = client.subscribe({
      onEvent: (event) => {
        if (event.type === 'hello') return

        startTransition(() => {
          setLoading(true)
          setStatus((current) => ({
            ...current,
            lastEvent: event.type,
          }))
        })

        client.refreshWithLiveFallback(snapshotRef.current).then((data) => {
          startTransition(() => {
            setSnapshot(data)
            setLoading(false)
            setStatus((current) => ({
              ...current,
              lastUpdatedAt: data.updatedAt,
            }))
          })
        }).catch((e) => {
           if (e instanceof AuthError) {
             setSessionState('signed-out')
           }
        })
      },
      onStatus: (connection) => {
        setStatus((current) => ({
          ...current,
          connection,
        }))
      },
    })

    return () => {
      unsubscribe?.()
    }
  }, [client, sessionState])

  const handleLogout = async () => {
    const ok = await client.logout?.()
    if (ok === false) return false
    setSessionState('signed-out')
    setSnapshot(createEmptySnapshot())
    setStatus({
      connection: 'offline',
      lastEvent: 'logout',
      lastUpdatedAt: new Date().toISOString(),
    })
    return true
  }

  if (sessionState === 'loading') {
    return <div className="app-shell" style={{ display: 'flex', alignItems: 'center', justifyContent: 'center', height: '100vh', color: '#888' }}>Starting ZigProbe Console...</div>
  }

  if (sessionState === 'signed-out') {
    return <LoginView client={client} onLoginSuccess={() => setSessionState('signed-in')} />
  }

  const activeLabel = routeLabel(route)

  return (
    <div className="app-shell">
      <aside className="sidebar">
        <div className="brand">
          <div className="brand__mark">ZP</div>
          <div>
            <p className="eyebrow">ZigProbe Control</p>
            <h1>Ops console</h1>
          </div>
        </div>

        <nav className="nav">
          {routes.map((item) => (
            <a
              className={`nav__item ${route === item ? 'is-active' : ''}`}
              href={`#/${item}`}
              key={item}
            >
              <span>{routeLabel(item)}</span>
              <small>{navHint(item)}</small>
            </a>
          ))}
        </nav>

        <div className="sidebar__footer">
          <Panel title="Control plane">
            <p className="panel-copy">
              {snapshot.settings.apiMode === 'live'
                ? `Connected to host API with ${snapshot.users.length} loaded console users.`
                : `Offline mode active. The host API is currently unreachable.`}
            </p>
            <div className="footer-grid">
              <div>
                <span>Base URL</span>
                <strong>{snapshot.settings.baseUrl}</strong>
              </div>
              <div>
                <span>Auth</span>
                <strong>
                  {snapshot.settings.role} / {sessionState}
                </strong>
              </div>
              <div>
                <span>Users</span>
                <strong>{snapshot.users.length}</strong>
              </div>
            </div>
          </Panel>
        </div>
      </aside>

      <main className="workspace">
        <header className="topbar">
          <div>
            <p className="eyebrow">Route</p>
            <h2>{activeLabel}</h2>
          </div>
          <div className="topbar__meta">
            <span className={`status-dot status-dot--${loading ? 'dim' : 'good'}`} />
            <span>{loading ? 'Syncing snapshot' : `Updated ${snapshot.updatedAt.slice(11, 19)}`}</span>
            <StatusPill status={status.connection} />
            <span className="topbar__event">Live {status.lastEvent}</span>
            <StatusPill status={snapshot.settings.apiMode} />
          </div>
        </header>

        {route === 'dashboard' ? <DashboardView snapshot={snapshot} /> : null}
        {route === 'agents' ? <AgentsView snapshot={snapshot} /> : null}
        {route === 'monitors' ? <MonitorsView client={client} snapshot={snapshot} onSynced={syncSnapshot} /> : null}
        {route === 'alerts' ? <AlertsView snapshot={snapshot} /> : null}
        {route === 'tasks' ? <TasksView client={client} snapshot={snapshot} onSynced={syncSnapshot} /> : null}
        {
          route === 'terminal' ? (
            <TerminalView
              client={client}
              snapshot={snapshot}
              onRefresh={() => {
                void syncSnapshot()
              }}
            />
          ) : null
        }
        {route === 'settings' ? <SettingsView snapshot={snapshot} onLogout={handleLogout} sessionState={sessionState} /> : null}
      </main>
    </div>
  )
}

function DashboardView({ snapshot }: { snapshot: ConsoleSnapshot }) {
  const summary = snapshot.dashboard.summary
  return (
    <>
      <section className="metric-grid">
        <MetricCard label="Online agents" value={summary.onlineAgents} detail={`${summary.offlineAgents} offline`} />
        <MetricCard label="Monitors" value={summary.activeMonitors} detail="HTTP, TCP, Ping, SSL" />
        <MetricCard label="Open alerts" value={summary.openAlerts} detail="Needs operator attention" />
        <MetricCard label="Task success" value={`${summary.taskSuccessRate}%`} detail="Last 24 hours" />
      </section>

      <div className="content-grid content-grid--dashboard">
        <Panel title="CPU trend">
          <Sparklines points={snapshot.dashboard.trends.cpu} />
        </Panel>
        <Panel title="Latency trend">
          <Sparklines points={snapshot.dashboard.trends.latency} />
        </Panel>
        <Panel title="Availability">
          <Sparklines points={snapshot.dashboard.trends.availability} />
        </Panel>
      </div>

      <RouteSection
        eyebrow="Activity feed"
        title="Latest control-plane events"
        subtitle="Fast-moving state for operators and admins."
      >
        <div className="feed">
          {snapshot.dashboard.activity.map((item) => (
            <article className="feed__item" key={item.id}>
              <div className={`feed__mark feed__mark--${statusTone(item.state)}`} />
              <div>
                <div className="feed__head">
                  <strong>{item.title}</strong>
                  <span>{item.when}</span>
                </div>
                <p>{item.detail}</p>
              </div>
            </article>
          ))}
        </div>
      </RouteSection>
    </>
  )
}

function AgentsView({ snapshot }: { snapshot: ConsoleSnapshot }) {
  return (
    <RouteSection
      eyebrow="Fleet"
      title="Agents"
      subtitle="Status, load, module coverage, and recent presence."
      action={<Tag>{snapshot.agents.length} nodes</Tag>}
    >
      <div className="stack">
        {snapshot.agents.map((agent) => (
          <Panel key={agent.id} title={`${agent.name} · ${agent.hostname}`}>
            <div className="agent-card">
              <div className="agent-card__meta">
                <StatusPill status={agent.status} />
                <span>{agent.platform}</span>
                <span>{agent.arch}</span>
                <span>{agent.zone}</span>
                <span>Seen {agent.lastSeen}</span>
              </div>
              <div className="agent-card__metrics">
                <MetricCard label="CPU" value={formatPercent(agent.cpu)} detail={`Uptime ${agent.uptime}`} />
                <MetricCard label="Memory" value={formatPercent(agent.memory)} detail={agent.networkRx} />
                <MetricCard label="Disk" value={formatPercent(agent.disk)} detail={agent.networkTx} />
              </div>
              <div className="tag-row">
                {agent.tags.map((tag) => (
                  <Tag key={tag}>{tag}</Tag>
                ))}
              </div>
              <div className="module-list">
                {agent.modules.map((module) => (
                  <div key={module.name} className="module-list__item">
                    <span>{module.name}</span>
                    <strong>{module.version}</strong>
                    <StatusPill status={module.enabled ? 'healthy' : 'offline'} />
                  </div>
                ))}
              </div>
            </div>
          </Panel>
        ))}
      </div>
    </RouteSection>
  )
}

function MonitorsView({
  client,
  snapshot,
  onSynced,
}: {
  client: ControlPlaneClient
  snapshot: ConsoleSnapshot
  onSynced: () => Promise<void>
}) {
  const initialAgent = snapshot.agents[0]?.id ?? ''
  const [draft, setDraft] = useState<MonitorCreateInput>({
    name: 'New monitor',
    type: 'http',
    target: 'https://example.com',
    schedule: '*/1 * * * *',
    agentId: initialAgent,
    threshold: 1500,
  })
  const [saving, setSaving] = useState(false)
  const [message, setMessage] = useState<string | null>(null)

  useEffect(() => {
    if (!draft.agentId && initialAgent) {
      setDraft((current) => ({ ...current, agentId: initialAgent }))
    }
  }, [draft.agentId, initialAgent])

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    setSaving(true)
    setMessage(null)
    try {
      const result = await client.createMonitor(draft)
      if (!result) {
        setMessage('Host API rejected the monitor create request.')
        return
      }
      await onSynced()
      setMessage(`Created monitor ${result.name}`)
    } finally {
      setSaving(false)
    }
  }

  return (
    <RouteSection
      eyebrow="Checks"
      title="Monitors"
      subtitle="HTTP, TCP, Ping, and SSL targets with agent affinity."
      action={<Tag>{snapshot.monitors.length} targets</Tag>}
    >
      <div className="route-grid route-grid--stacked">
        <Panel title="Add monitor">
          <form className="composer" onSubmit={submit}>
            <div className="composer__grid">
              <label className="field">
                <span>Name</span>
                <input value={draft.name} onChange={(event) => setDraft({ ...draft, name: event.target.value })} />
              </label>
              <label className="field">
                <span>Type</span>
                <select value={draft.type} onChange={(event) => setDraft({ ...draft, type: event.target.value as MonitorCreateInput['type'] })}>
                  <option value="http">HTTP</option>
                  <option value="tcp">TCP</option>
                  <option value="ping">Ping</option>
                  <option value="ssl">SSL</option>
                </select>
              </label>
              <label className="field field--wide">
                <span>Target</span>
                <input value={draft.target} onChange={(event) => setDraft({ ...draft, target: event.target.value })} />
              </label>
              <label className="field">
                <span>Agent</span>
                <select value={draft.agentId} onChange={(event) => setDraft({ ...draft, agentId: event.target.value })}>
                  {snapshot.agents.map((agent) => (
                    <option key={agent.id} value={agent.id}>
                      {agent.id}
                    </option>
                  ))}
                </select>
              </label>
              <label className="field">
                <span>Schedule</span>
                <input
                  value={draft.schedule}
                  onChange={(event) => setDraft({ ...draft, schedule: event.target.value })}
                  placeholder="manual, every:5m, or cron"
                />
              </label>
              <label className="field">
                <span>Threshold ms</span>
                <input
                  type="number"
                  min={100}
                  step={50}
                  value={draft.threshold}
                  onChange={(event) => setDraft({ ...draft, threshold: Number(event.target.value) })}
                />
              </label>
            </div>
            <div className="composer__footer">
              <button className="primary-button" type="submit" disabled={saving || !draft.agentId}>
                {saving ? 'Creating…' : 'Create monitor'}
              </button>
              <span className="composer__hint">{scheduleCapabilityHint()} POSTs to `/api/monitors` and refreshes the live list.</span>
            </div>
            {message ? <p className="composer__message">{message}</p> : null}
          </form>
        </Panel>

        <div className="table-card">
          {snapshot.monitors.map((monitor) => (
            <div className="table-row" key={monitor.id}>
              <div>
                <strong>{monitor.name}</strong>
                <p>{monitor.target}</p>
              </div>
              <div>
                <span>{monitor.type.toUpperCase()}</span>
                <p>{describeSchedule(monitor.schedule)}</p>
              </div>
              <div>
                <StatusPill status={monitor.status} />
                <p>{monitor.latency}</p>
              </div>
              <div>
                <span>{monitor.agentId}</span>
                <p>{monitor.lastChecked}</p>
              </div>
            </div>
          ))}
        </div>
      </div>
    </RouteSection>
  )
}

function AlertsView({ snapshot }: { snapshot: ConsoleSnapshot }) {
  return (
    <RouteSection eyebrow="Incidents" title="Alerts" subtitle="Rules, triggers, and delivery channels." action={<Tag>{snapshot.alerts.length} rules</Tag>}>
      <div className="route-grid">
        <Panel title="Operator note">
          <p className="panel-copy">
            Alert rules are currently read-only from the host API. The console shows live incidents and delivery
            targets, and it can refresh immediately when the host pushes new events.
          </p>
          <div className="button-row">
            <button className="ghost-button" type="button" onClick={() => navigator.clipboard.writeText(JSON.stringify(snapshot.alerts, null, 2))}>
              Copy alert snapshot
            </button>
            <button
              className="ghost-button"
              type="button"
              onClick={() => navigator.clipboard.writeText('webhook + in-app alert posture')}
            >
              Copy alert posture
            </button>
          </div>
        </Panel>

        <div className="stack">
          {snapshot.alerts.map((rule) => (
            <Panel key={rule.id} title={rule.name} footer={<StatusPill status={rule.status} />}>
              <div className="detail-grid">
                <div>
                  <span>Target</span>
                  <strong>{rule.target}</strong>
                </div>
                <div>
                  <span>Condition</span>
                  <strong>{rule.condition}</strong>
                </div>
                <div>
                  <span>Channels</span>
                  <strong>{rule.channels.join(' · ')}</strong>
                </div>
                <div>
                  <span>Last trigger</span>
                  <strong>{rule.lastTriggered}</strong>
                </div>
              </div>
            </Panel>
          ))}
        </div>
      </div>
    </RouteSection>
  )
}

function TasksView({
  client,
  snapshot,
  onSynced,
}: {
  client: ControlPlaneClient
  snapshot: ConsoleSnapshot
  onSynced: () => Promise<void>
}) {
  const initialAgent = snapshot.agents[0]?.id ?? ''
  const [draft, setDraft] = useState<TaskCreateInput>({
    name: 'New task',
    agentId: initialAgent,
    command: 'echo hello',
    schedule: '',
    timeoutSec: 30,
  })
  const [saving, setSaving] = useState(false)
  const [message, setMessage] = useState<string | null>(null)

  useEffect(() => {
    if (!draft.agentId && initialAgent) {
      setDraft((current) => ({ ...current, agentId: initialAgent }))
    }
  }, [draft.agentId, initialAgent])

  const submit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    setSaving(true)
    setMessage(null)
    try {
      const result = await client.createTask(draft)
      if (!result) {
        setMessage('Host API rejected the task create request.')
        return
      }
      await onSynced()
      setMessage(`Created task ${result.name}`)
    } finally {
      setSaving(false)
    }
  }

  return (
    <RouteSection
      eyebrow="Automation"
      title="Tasks"
      subtitle="Run books, schedules, and the latest execution output."
      action={<Tag>{snapshot.tasks.length} tasks</Tag>}
    >
      <div className="route-grid route-grid--stacked">
        <Panel title="Create task">
          <form className="composer" onSubmit={submit}>
            <div className="composer__grid">
              <label className="field">
                <span>Name</span>
                <input value={draft.name} onChange={(event) => setDraft({ ...draft, name: event.target.value })} />
              </label>
              <label className="field">
                <span>Agent</span>
                <select value={draft.agentId} onChange={(event) => setDraft({ ...draft, agentId: event.target.value })}>
                  {snapshot.agents.map((agent) => (
                    <option key={agent.id} value={agent.id}>
                      {agent.id}
                    </option>
                  ))}
                </select>
              </label>
              <label className="field field--wide">
                <span>Command</span>
                <input value={draft.command} onChange={(event) => setDraft({ ...draft, command: event.target.value })} />
              </label>
              <label className="field">
                <span>Schedule</span>
                <input
                  value={draft.schedule}
                  onChange={(event) => setDraft({ ...draft, schedule: event.target.value })}
                  placeholder="manual, every:5m, or cron"
                />
              </label>
              <label className="field">
                <span>Timeout sec</span>
                <input
                  type="number"
                  min={5}
                  step={5}
                  value={draft.timeoutSec}
                  onChange={(event) => setDraft({ ...draft, timeoutSec: Number(event.target.value) })}
                />
              </label>
            </div>
            <div className="composer__footer">
              <button className="primary-button" type="submit" disabled={saving || !draft.agentId}>
                {saving ? 'Creating…' : 'Create task'}
              </button>
              <span className="composer__hint">{scheduleCapabilityHint()} POSTs to `/api/tasks` and updates the live task list.</span>
            </div>
            {message ? <p className="composer__message">{message}</p> : null}
          </form>
        </Panel>

        <div className="stack">
          {snapshot.tasks.map((task) => (
            <Panel key={task.id} title={task.name}>
              <div className="detail-grid detail-grid--wide">
                <div>
                  <span>Command</span>
                  <strong>{task.command}</strong>
                </div>
                <div>
                  <span>Schedule</span>
                  <strong>{describeSchedule(task.schedule)}</strong>
                </div>
                <div>
                  <span>Agent</span>
                  <strong>{task.agentId}</strong>
                </div>
                <div>
                  <span>Timeout</span>
                  <strong>{task.timeoutSec}s</strong>
                </div>
              </div>
              <div className="task-run">
                <StatusPill status={task.lastRun.status} />
                <span>Run {task.lastRun.startedAt}</span>
                <span>{task.lastRun.duration}</span>
                <p>{task.lastRun.output}</p>
              </div>
            </Panel>
          ))}
        </div>
      </div>
    </RouteSection>
  )
}

function XTermPanel({
  client,
  sessionId,
  onClose,
}: {
  client: ControlPlaneClient
  sessionId: string
  onClose: () => void
}) {
  const containerRef = useRef<HTMLDivElement>(null)
  const [status, setStatus] = useState<LiveConnectionState>('connecting')

  const onCloseRef = useRef(onClose)
  useEffect(() => {
    onCloseRef.current = onClose
  }, [onClose])

  useEffect(() => {
    if (!containerRef.current || !client.connectTerminal) return

    const terminal = new Terminal({
      cursorBlink: true,
      fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace',
      fontSize: 14,
      theme: {
        background: '#111',
        foreground: '#eee',
      },
    })

    const fitAddon = new FitAddon()
    terminal.loadAddon(fitAddon)
    terminal.open(containerRef.current)
    
    // Slight delay to allow DOM to render
    setTimeout(() => {
      fitAddon.fit()
    }, 10)

    const connection = client.connectTerminal(sessionId, {
      onData: (data) => {
        terminal.write(data)
      },
      onClosed: () => {
        setStatus('offline')
        onCloseRef.current()
      },
      onStatus: (st) => {
        setStatus(st)
      },
    })

    terminal.onData((data) => {
      connection?.send(data)
    })

    const handleResize = () => {
      fitAddon.fit()
      if (connection) {
        connection.resize(terminal.rows, terminal.cols)
      }
    }

    window.addEventListener('resize', handleResize)

    // Wait for fit to apply before sending resize
    setTimeout(() => {
      if (connection) {
        connection.resize(terminal.rows, terminal.cols)
      }
    }, 50)

    return () => {
      window.removeEventListener('resize', handleResize)
      connection?.close()
      terminal.dispose()
    }
  }, [client, sessionId])

  return (
    <div style={{ display: 'flex', flexDirection: 'column', height: '100%', borderRadius: '8px', overflow: 'hidden', border: '1px solid var(--border-color)' }}>
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', padding: '8px 16px', background: '#222', color: '#fff' }}>
        <span style={{ fontSize: '13px' }}>Session {sessionId} &middot; {status}</span>
        <button className="ghost-button" style={{ color: '#fff' }} onClick={onClose}>
          Close Session
        </button>
      </div>
      <div ref={containerRef} style={{ flexGrow: 1, minHeight: '400px', padding: '8px', background: '#111' }} />
    </div>
  )
}

function TerminalView({ client, snapshot, onRefresh }: { client: ControlPlaneClient; snapshot: ConsoleSnapshot; onRefresh: () => void }) {
  const [activeSessionId, setActiveSessionId] = useState<string | null>(null)
  const [selectedAgent, setSelectedAgent] = useState<string>(snapshot.agents[0]?.id ?? '')
  const [starting, setStarting] = useState(false)
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    if (!selectedAgent && snapshot.agents.length > 0) {
      setSelectedAgent(snapshot.agents[0].id)
    }
  }, [snapshot.agents, selectedAgent])

  const handleStartSession = async (e: FormEvent) => {
    e.preventDefault()
    if (!client.openTerminalSession) return
    setStarting(true)
    setError(null)
    try {
      const session = await client.openTerminalSession({ agentId: selectedAgent })
      if (session) {
        setActiveSessionId(session.id)
        onRefresh()
      } else {
        setError('Failed to start terminal session.')
      }
    } finally {
      setStarting(false)
    }
  }

  const handleCloseSession = async (id: string) => {
    if (activeSessionId === id) {
      setActiveSessionId(null)
    }
    if (client.closeTerminalSession) {
      await client.closeTerminalSession(id)
      onRefresh()
    }
  }

  return (
    <RouteSection eyebrow="Remote access" title="Terminal" subtitle="Interactive sessions and audit trail." action={<Tag>{snapshot.terminalSessions.length} sessions</Tag>}>
      <div className="route-grid route-grid--stacked">
        <Panel title="Start Terminal Session">
          <form className="composer" onSubmit={handleStartSession}>
            <div className="composer__grid">
              <label className="field">
                <span>Agent</span>
                <select value={selectedAgent} onChange={(e) => setSelectedAgent(e.target.value)}>
                  {snapshot.agents.length === 0 && <option value="">No agents available</option>}
                  {snapshot.agents.map((agent) => (
                    <option key={agent.id} value={agent.id}>
                      {agent.id} ({agent.hostname})
                    </option>
                  ))}
                </select>
              </label>
            </div>
            <div className="composer__footer">
              <button className="primary-button" type="submit" disabled={starting || !selectedAgent || !client.openTerminalSession}>
                {starting ? 'Connecting…' : 'Open terminal'}
              </button>
              <span className="composer__hint">Requires agent terminal module to be enabled.</span>
            </div>
            {error && <p className="composer__message">{error}</p>}
          </form>
        </Panel>

        {activeSessionId && (
          <XTermPanel
            client={client}
            sessionId={activeSessionId}
            onClose={() => void handleCloseSession(activeSessionId)}
          />
        )}

        <Panel title="Sessions">
          <div className="button-row" style={{ marginBottom: '16px' }}>
            <button className="ghost-button" type="button" onClick={onRefresh}>
              Refresh sessions
            </button>
          </div>
          <div className="session-list">
            {snapshot.terminalSessions.length === 0 && <p className="panel-copy">No active or recent terminal sessions.</p>}
            {snapshot.terminalSessions.map((session) => (
              <div className="session-list__item" key={session.id}>
                <div>
                  <strong>{session.agentId}</strong>
                  <p>
                    {session.user} · {session.tty}
                  </p>
                </div>
                <StatusPill status={session.status} />
                <div>
                  <span>Opened {session.openedAt}</span>
                  <p>Activity {session.lastActivity}</p>
                </div>
                <div style={{ display: 'flex', gap: '8px' }}>
                  {session.status === 'active' && (
                    <>
                      <button className="ghost-button" onClick={() => setActiveSessionId(session.id)}>
                        Attach
                      </button>
                      <button className="ghost-button" onClick={() => void handleCloseSession(session.id)}>
                        Kill
                      </button>
                    </>
                  )}
                </div>
              </div>
            ))}
          </div>
        </Panel>
      </div>
    </RouteSection>
  )
}

function SettingsView({
  snapshot,
  onLogout,
  sessionState,
}: {
  snapshot: ConsoleSnapshot
  onLogout: () => Promise<boolean>
  sessionState: 'signed-in' | 'signed-out'
}) {
  const [loggingOut, setLoggingOut] = useState(false)
  const [message, setMessage] = useState<string | null>(null)

  const handleLogout = async () => {
    setLoggingOut(true)
    setMessage(null)
    try {
      const ok = await onLogout()
      setMessage(ok ? 'Signed out. The console is now using local fallback data.' : 'Sign out failed.')
    } finally {
      setLoggingOut(false)
    }
  }

  return (
    <RouteSection eyebrow="Administration" title="Settings" subtitle="Identity, access policy, host integration, and loaded console users.">
      <div className="settings-grid">
        <Panel title="Console identity">
          <div className="detail-grid">
            <div>
              <span>User</span>
              <strong>{snapshot.settings.consoleUser}</strong>
            </div>
            <div>
              <span>Role</span>
              <strong>{snapshot.settings.role}</strong>
            </div>
            <div>
              <span>API mode</span>
              <strong>{snapshot.settings.apiMode}</strong>
            </div>
            <div>
              <span>Updated</span>
              <strong>{snapshot.updatedAt}</strong>
            </div>
            <div>
              <span>Users</span>
              <strong>{snapshot.users.length}</strong>
            </div>
            <div>
              <span>Session</span>
              <strong>{sessionState}</strong>
            </div>
          </div>
          <div className="button-row">
            <button className="ghost-button" type="button" onClick={() => void handleLogout()} disabled={loggingOut || sessionState === 'signed-out'}>
              {loggingOut ? 'Signing out…' : sessionState === 'signed-out' ? 'Signed out' : 'Sign out'}
            </button>
          </div>
          {message ? <p className="composer__message">{message}</p> : null}
        </Panel>
        <Panel title="Agent access">
          <div className="detail-grid">
            <div>
              <span>Token count</span>
              <strong>{snapshot.settings.agentTokenCount}</strong>
            </div>
            <div>
              <span>Terminal policy</span>
              <strong>{snapshot.settings.terminalPolicy}</strong>
            </div>
            <div>
              <span>Base URL</span>
              <strong>{snapshot.settings.baseUrl}</strong>
            </div>
            <div>
              <span>Auth</span>
              <strong>local account + RBAC</strong>
            </div>
            <div>
              <span>Roles</span>
              <strong>admin · operator · viewer</strong>
            </div>
          </div>
          <p className="panel-copy">{snapshot.settings.apiMode === 'live' ? 'Host-backed auth and user registry are live.' : 'Offline fallback data is shown since the host API is unreachable.'}</p>
        </Panel>
        <Panel title="Console users">
          <p className="panel-copy">Loaded from `/api/users` and kept in sync with the host registry.</p>
          <div className="session-list">
            {snapshot.users.map((user) => (
              <div className="session-list__item" key={user.id}>
                <div>
                  <strong>{user.username}</strong>
                  <p>{user.createdAt}</p>
                </div>
                <Tag>{user.role}</Tag>
                <div>
                  <span>Role</span>
                  <p>{user.role}</p>
                </div>
              </div>
            ))}
          </div>
        </Panel>
      </div>
    </RouteSection>
  )
}

function resolveRoute(): RouteKey {
  const hash = window.location.hash.replace(/^#\/?/, '')
  if (routes.includes(hash as RouteKey)) return hash as RouteKey
  return 'dashboard'
}

function navHint(route: RouteKey): string {
  switch (route) {
    case 'dashboard':
      return 'status pulse'
    case 'agents':
      return 'fleet view'
    case 'monitors':
      return 'checks'
    case 'alerts':
      return 'incidents'
    case 'tasks':
      return 'automation'
    case 'terminal':
      return 'interactive'
    case 'settings':
      return 'identity'
  }
}

function LoginView({ client, onLoginSuccess }: { client: ControlPlaneClient; onLoginSuccess: () => void }) {
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const handleLogin = async (e: FormEvent) => {
    e.preventDefault()
    if (!client.login) return
    setLoading(true)
    setError(null)
    try {
      const success = await client.login(username, password)
      if (success) {
        onLoginSuccess()
      } else {
        setError('Invalid username or password')
      }
    } catch {
      setError('Connection failed. Is the host running?')
    } finally {
      setLoading(false)
    }
  }

  return (
    <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'center', minHeight: '100vh', background: 'var(--background)', color: 'var(--text-primary)' }}>
      <div style={{ width: '100%', maxWidth: '380px' }}>
        <Panel title="ZigProbe Login">
          <form className="composer" onSubmit={handleLogin} style={{ borderTop: 'none', padding: '0', background: 'transparent' }}>
            <div className="composer__grid" style={{ display: 'flex', flexDirection: 'column', gap: '16px', padding: '16px' }}>
              <label className="field">
                <span>Username</span>
                <input autoFocus value={username} onChange={(e) => setUsername(e.target.value)} disabled={loading} required />
              </label>
              <label className="field">
                <span>Password</span>
                <input type="password" value={password} onChange={(e) => setPassword(e.target.value)} disabled={loading} required />
              </label>
              {error && <p style={{ color: 'var(--critical-color)', fontSize: '13px', margin: 0 }}>{error}</p>}
            </div>
            <div className="composer__footer" style={{ borderTop: '1px solid var(--border-color)' }}>
              <button className="primary-button" type="submit" disabled={loading || !username || !password} style={{ width: '100%', justifyContent: 'center' }}>
                {loading ? 'Authenticating...' : 'Sign In'}
              </button>
            </div>
          </form>
        </Panel>
      </div>
    </div>
  )
}

export default App

