export function formatPercent(value: number): string {
  return `${Math.round(value)}%`
}

export function formatTimeLabel(value: string): string {
  return value
}

export function statusTone(status: string): 'good' | 'warn' | 'bad' | 'dim' {
  if (status === 'healthy' || status === 'online' || status === 'success' || status === 'connected') return 'good'
  if (status === 'warning' || status === 'stale' || status === 'recovering' || status === 'connecting' || status === 'reconnecting')
    return 'warn'
  if (status === 'critical' || status === 'offline' || status === 'failed') return 'bad'
  return 'dim'
}

export function routeLabel(route: string): string {
  switch (route) {
    case 'dashboard':
      return 'Dashboard'
    case 'agents':
      return 'Agents'
    case 'monitors':
      return 'Monitors'
    case 'alerts':
      return 'Alerts'
    case 'tasks':
      return 'Tasks'
    case 'terminal':
      return 'Terminal'
    case 'settings':
      return 'Settings'
    default:
      return 'Dashboard'
  }
}

export function describeSchedule(input: string): string {
  const value = input.trim()
  if (!value) return 'manual'
  if (value.startsWith('every:')) {
    return `every ${value.slice('every:'.length).trim()}`
  }
  return `cron ${value}`
}

export function scheduleCapabilityHint(): string {
  return 'Supports manual, every:<duration>, and cron subsets like */1 * * * *.'
}
