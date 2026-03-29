import type {
  Agent,
  AgentEvent,
  AgentMetric,
  AlertRule,
  ConsoleSnapshot,
  DashboardSnapshot,
  LiveConnectionState,
  MonitorTarget,
  MonitorCreateInput,
  SettingsState,
  TaskCreateInput,
  TaskItem,
  TerminalSession,
  UserAccount,
} from './types'

type Fetcher = typeof fetch

const DEFAULT_TIMEOUT_MS = 5000

export interface SnapshotClientOptions {
  baseUrl?: string
  fetchImpl?: Fetcher
}

export interface LiveEvent {
  type: string
  payload: Record<string, unknown>
}

export interface LiveEventListener {
  onEvent: (event: LiveEvent) => void
  onStatus?: (state: LiveConnectionState) => void
}

export interface TerminalConnection {
  send(data: string): void
  resize(rows: number, cols: number): void
  close(): void
}

export class AuthError extends Error {
  constructor() {
    super('Unauthorized')
    this.name = 'AuthError'
  }
}

export function createEmptySnapshot(): ConsoleSnapshot {
  return {
    dashboard: {
      summary: { onlineAgents: 0, offlineAgents: 0, activeMonitors: 0, openAlerts: 0, taskSuccessRate: 100, terminalSessions: 0 },
      trends: { cpu: [], latency: [], availability: [] },
      activity: [],
    },
    agents: [],
    agentEvents: [],
    agentMetrics: {},
    monitors: [],
    alerts: [],
    tasks: [],
    terminalSessions: [],
    users: [],
    settings: {
      baseUrl: '',
      apiMode: 'live',
      consoleUser: '',
      role: 'viewer',
      agentTokenCount: 1,
      terminalPolicy: '',
    },
    updatedAt: new Date().toISOString(),
  }
}

export class SnapshotClient {
  private readonly baseUrl: string
  private readonly fetchImpl: Fetcher

  constructor(options: SnapshotClientOptions = {}) {
    this.baseUrl = stripTrailingSlash(options.baseUrl ?? import.meta.env.VITE_API_BASE_URL ?? '')
    this.fetchImpl = options.fetchImpl ?? fetch
  }

  async load(): Promise<ConsoleSnapshot> {
    const empty = createEmptySnapshot()
    
    // Test auth first
    try {
      const meResponse = await this.tryFetch<{ username: string; role: string }>('/api/auth/me', { username: '', role: '' }, true)
      if (meResponse.data) {
        empty.settings.consoleUser = meResponse.data.username
        empty.settings.role = meResponse.data.role as 'admin' | 'operator' | 'viewer'
      }
    } catch (e) {
      if (e instanceof AuthError) throw e
      return empty
    }

    try {
      const [dashboard, agents, agentEvents, agentMetrics, monitors, alerts, tasks, terminalSessions, users, settings] =
        await Promise.all([
          this.tryFetch<DashboardSnapshot>('/api/dashboard', empty.dashboard),
          this.tryFetch<Agent[]>('/api/agents', empty.agents),
          this.tryFetch<AgentEvent[]>('/api/events', empty.agentEvents),
          this.tryFetch<Record<string, AgentMetric[]>>('/api/metrics', empty.agentMetrics),
          this.tryFetch<MonitorTarget[]>('/api/monitors', empty.monitors),
          this.tryFetch<AlertRule[]>('/api/alerts', empty.alerts),
          this.tryFetch<TaskItem[]>('/api/tasks', empty.tasks),
          this.tryFetch<TerminalSession[]>('/api/terminal/sessions', empty.terminalSessions),
          this.tryFetch<UserAccount[]>('/api/users', empty.users),
          this.tryFetch<SettingsState>('/api/settings', empty.settings),
        ])

      return {
        dashboard: dashboard.data,
        agents: agents.data,
        agentEvents: agentEvents.data,
        agentMetrics: agentMetrics.data,
        monitors: monitors.data,
        alerts: alerts.data,
        tasks: tasks.data,
        terminalSessions: terminalSessions.data,
        users: users.data,
        settings: {
          ...settings.data,
          apiMode: 'live',
        },
        updatedAt: new Date().toISOString(),
      }
    } catch (e) {
      if (e instanceof AuthError) throw e
      console.error('Failed to load snapshot data', e)
      return empty
    }
  }

  async refreshWithLiveFallback(previous: ConsoleSnapshot): Promise<ConsoleSnapshot> {
    try {
      return await this.load()
    } catch (e) {
      if (e instanceof AuthError) throw e
      return previous
    }
  }

  async createMonitor(input: MonitorCreateInput): Promise<MonitorTarget | null> {
    return this.postJson<Record<string, unknown>, MonitorTarget>('/api/monitors', {
      ...input,
      agent_id: input.agentId,
    })
  }

  async createTask(input: TaskCreateInput): Promise<TaskItem | null> {
    return this.postJson<Record<string, unknown>, TaskItem>('/api/tasks', {
      ...input,
      agent_id: input.agentId,
      timeout_sec: input.timeoutSec,
    })
  }

  async login(username: string, password: string): Promise<boolean> {
    const result = await this.postJson<{username: string, password: string}, {username: string}>('/api/auth/login', { username, password })
    return result != null
  }

  async logout(): Promise<boolean> {
    const result = await this.postJson<Record<string, never>, { ok?: boolean }>('/api/auth/logout', {})
    return result?.ok !== false
  }

  async openTerminalSession(input: { agentId: string; tty?: string }): Promise<TerminalSession | null> {
    return this.postJson<Record<string, unknown>, TerminalSession>('/api/terminal/sessions', {
      agent_id: input.agentId,
      tty: input.tty ?? 'xterm-256color',
    })
  }

  async closeTerminalSession(id: string): Promise<TerminalSession | null> {
    const controller = new AbortController()
    const timer = window.setTimeout(() => controller.abort(), DEFAULT_TIMEOUT_MS)

    try {
      const response = await this.fetchImpl(`${this.baseUrl}/api/terminal/sessions/${id}`, {
        method: 'DELETE',
        signal: controller.signal,
        credentials: 'include',
        headers: {
          Accept: 'application/json',
        },
      })
      if (!response.ok) {
        if (response.status === 401) throw new AuthError()
        return null
      }
      return (await response.json()) as TerminalSession
    } catch (e) {
      if (e instanceof AuthError) throw e
      return null
    } finally {
      window.clearTimeout(timer)
    }
  }

  connectTerminal(
    id: string,
    listener: {
      onData: (data: string) => void
      onSession?: (session: Record<string, unknown>) => void
      onClosed?: (payload: Record<string, unknown>) => void
      onStatus?: (state: LiveConnectionState) => void
    },
  ): TerminalConnection | null {
    const wsBase = (this.baseUrl || window.location.origin).replace(/^http/, 'ws')
    const socket = new WebSocket(`${wsBase}/ws/terminal/${id}`)
    listener.onStatus?.('connecting')

    socket.onopen = () => listener.onStatus?.('connected')
    socket.onerror = () => listener.onStatus?.('reconnecting')
    socket.onclose = () => {
      listener.onStatus?.('offline')
    }
    socket.onmessage = (event) => {
      try {
        const frame = JSON.parse(event.data) as LiveEvent
        if (frame.type === 'terminal.data') {
          listener.onData(String(frame.payload?.data ?? ''))
          return
        }
        if (frame.type === 'terminal.session') {
          listener.onSession?.(frame.payload)
          return
        }
        if (frame.type === 'terminal.closed') {
          listener.onClosed?.(frame.payload)
        }
      } catch {
        // Ignore malformed terminal frames.
      }
    }

    return {
      send(data: string) {
        if (socket.readyState !== WebSocket.OPEN) return
        socket.send(JSON.stringify({ type: 'terminal.input', payload: { data } }))
      },
      resize(rows: number, cols: number) {
        if (socket.readyState !== WebSocket.OPEN) return
        socket.send(JSON.stringify({ type: 'terminal.resize', payload: { rows, cols } }))
      },
      close() {
        if (socket.readyState === WebSocket.OPEN) {
          socket.send(JSON.stringify({ type: 'terminal.close', payload: { reason: 'user_closed' } }))
        }
        if (socket.readyState === WebSocket.OPEN || socket.readyState === WebSocket.CONNECTING) {
          socket.close()
        }
      },
    }
  }

  subscribe(listener: LiveEventListener | ((event: LiveEvent) => void)): (() => void) | null {
    const onEvent = typeof listener === 'function' ? listener : listener.onEvent
    const onStatus = typeof listener === 'function' ? undefined : listener.onStatus
    const wsBase = (this.baseUrl || window.location.origin).replace(/^http/, 'ws')
    let active = true
    let reconnectTimer: number | null = null
    let socket: WebSocket | null = null
    let retryDelay = 500

    const updateStatus = (state: LiveConnectionState) => {
      onStatus?.(state)
    }

    const connect = () => {
      if (!active) return

      updateStatus(socket ? 'reconnecting' : 'connecting')
      socket = new WebSocket(`${wsBase}/ws/app`)

      socket.onopen = () => {
        if (!active) return
        retryDelay = 500
        updateStatus('connected')
      }

      socket.onmessage = (event) => {
        try {
          onEvent(JSON.parse(event.data) as LiveEvent)
        } catch {
          // Ignore malformed frames and keep the console running.
        }
      }

      socket.onerror = () => {
        if (!active) return
        updateStatus('reconnecting')
      }

      socket.onclose = () => {
        if (!active) return
        updateStatus('offline')
        reconnectTimer = window.setTimeout(connect, retryDelay)
        retryDelay = Math.min(retryDelay * 2, 10_000)
      }
    }

    connect()

    return () => {
      active = false
      if (reconnectTimer) {
        window.clearTimeout(reconnectTimer)
      }
      if (socket && (socket.readyState === WebSocket.OPEN || socket.readyState === WebSocket.CONNECTING)) {
        socket.close()
      }
    }
  }

  private async tryFetch<T>(path: string, fallback: T, isAuthCheck: boolean = false): Promise<{ data: T }> {
    const controller = new AbortController()
    const timer = window.setTimeout(() => controller.abort(), DEFAULT_TIMEOUT_MS)

    try {
      const response = await this.fetchImpl(`${this.baseUrl}${path}`, {
        signal: controller.signal,
        credentials: 'include',
        headers: {
          Accept: 'application/json',
        },
      })
      if (!response.ok) {
        if (response.status === 401) throw new AuthError()
        if (isAuthCheck) return { data: fallback }
        return { data: fallback }
      }
      return { data: (await response.json()) as T }
    } catch (e) {
      if (e instanceof AuthError) throw e
      return { data: fallback }
    } finally {
      window.clearTimeout(timer)
    }
  }

  private async postJson<TInput extends object, TOutput>(path: string, payload: TInput): Promise<TOutput | null> {
    const controller = new AbortController()
    const timer = window.setTimeout(() => controller.abort(), DEFAULT_TIMEOUT_MS)

    try {
      const response = await this.fetchImpl(`${this.baseUrl}${path}`, {
        method: 'POST',
        signal: controller.signal,
        credentials: 'include',
        headers: {
          Accept: 'application/json',
          'Content-Type': 'application/json',
        },
        body: JSON.stringify(payload),
      })
      if (!response.ok) {
        if (response.status === 401) throw new AuthError()
        return null
      }
      return (await response.json()) as TOutput
    } catch (e) {
      if (e instanceof AuthError) throw e
      return null
    } finally {
      window.clearTimeout(timer)
    }
  }
}

function stripTrailingSlash(input: string): string {
  return input.replace(/\/+$/, '')
}
