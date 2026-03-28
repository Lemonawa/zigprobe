export type RouteKey =
  | 'dashboard'
  | 'agents'
  | 'monitors'
  | 'alerts'
  | 'tasks'
  | 'terminal'
  | 'settings'

export type HealthState = 'healthy' | 'warning' | 'critical' | 'offline'
export type AgentStatus = 'online' | 'offline' | 'stale' | 'registered' | 'disabled'
export type MonitorType = 'http' | 'tcp' | 'ping' | 'ssl'
export type AlertStatus = 'triggered' | 'recovering' | 'resolved'
export type TaskStatus = 'queued' | 'running' | 'success' | 'failed' | 'scheduled'
export type TerminalStatus = 'active' | 'idle' | 'closed'
export type LiveConnectionState = 'idle' | 'connecting' | 'connected' | 'reconnecting' | 'offline'

export interface TrendPoint {
  label: string
  value: number
}

export interface DashboardSummary {
  onlineAgents: number
  offlineAgents: number
  activeMonitors: number
  openAlerts: number
  taskSuccessRate: number
  terminalSessions: number
}

export interface DashboardSnapshot {
  summary: DashboardSummary
  trends: {
    cpu: TrendPoint[]
    latency: TrendPoint[]
    availability: TrendPoint[]
  }
  activity: ActivityItem[]
}

export interface ActivityItem {
  id: string
  title: string
  detail: string
  when: string
  state: HealthState
}

export interface Agent {
  id: string
  name: string
  status: AgentStatus
  hostname: string
  platform: string
  arch: string
  zone: string
  tags: string[]
  lastSeen: string
  uptime: string
  cpu: number
  memory: number
  disk: number
  networkRx: string
  networkTx: string
  modules: ModuleCapability[]
}

export interface ModuleCapability {
  name: string
  version: string
  enabled: boolean
}

export interface AgentEvent {
  id: string
  kind: string
  message: string
  when: string
}

export interface AgentMetric {
  module: string
  values: Record<string, string | number>
}

export interface MonitorTarget {
  id: string
  name: string
  type: MonitorType
  target: string
  status: HealthState
  latency: string
  agentId: string
  schedule: string
  threshold: string
  lastChecked: string
}

export interface MonitorCreateInput {
  name: string
  type: MonitorType
  target: string
  schedule: string
  agentId: string
  threshold: number
}

export interface AlertRule {
  id: string
  name: string
  target: string
  status: AlertStatus
  condition: string
  channels: string[]
  lastTriggered: string
}

export interface TaskRun {
  id: string
  taskId: string
  agentId: string
  status: TaskStatus
  command: string
  startedAt: string
  duration: string
  output: string
}

export interface TaskItem {
  id: string
  name: string
  agentId: string
  schedule: string
  command: string
  timeoutSec: number
  status: TaskStatus
  lastRun: TaskRun
}

export interface TaskCreateInput {
  name: string
  agentId: string
  command: string
  schedule: string
  timeoutSec: number
}

export interface TerminalSession {
  id: string
  agentId: string
  user: string
  status: TerminalStatus
  openedAt: string
  lastActivity: string
  tty: string
  wsPath?: string
  closeReason?: string
}

export interface UserAccount {
  id: number
  username: string
  role: 'admin' | 'operator' | 'viewer'
  createdAt: string
}

export interface SettingsState {
  baseUrl: string
  apiMode: 'live' | 'mock'
  consoleUser: string
  role: 'admin' | 'operator' | 'viewer'
  userCount?: number
  agentTokenCount: number
  terminalPolicy: string
  scheduler?: {
    monitor?: {
      enabled: boolean
      scheduledCount: number
    }
    task?: {
      enabled: boolean
      scheduledCount: number
      manualCount?: number
      mode?: string
    }
  }
}

export interface AppStatus {
  connection: LiveConnectionState
  lastEvent: string
  lastUpdatedAt: string
}

export interface ConsoleSnapshot {
  dashboard: DashboardSnapshot
  agents: Agent[]
  agentEvents: AgentEvent[]
  agentMetrics: Record<string, AgentMetric[]>
  monitors: MonitorTarget[]
  alerts: AlertRule[]
  tasks: TaskItem[]
  terminalSessions: TerminalSession[]
  users: UserAccount[]
  settings: SettingsState
  updatedAt: string
}
