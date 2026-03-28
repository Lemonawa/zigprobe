import type { ReactNode } from 'react'
import { statusTone } from '../lib/time'

export function StatusPill({ status }: { status: string }) {
  return <span className={`pill pill--${statusTone(status)}`}>{status}</span>
}

export function RouteSection({
  eyebrow,
  title,
  subtitle,
  children,
  action,
}: {
  eyebrow: string
  title: string
  subtitle: string
  children: ReactNode
  action?: ReactNode
}) {
  return (
    <section className="section">
      <div className="section__header">
        <div>
          <p className="eyebrow">{eyebrow}</p>
          <h2>{title}</h2>
          <p className="section__subtitle">{subtitle}</p>
        </div>
        {action ? <div className="section__action">{action}</div> : null}
      </div>
      {children}
    </section>
  )
}

export function MetricCard({
  label,
  value,
  detail,
}: {
  label: string
  value: string | number
  detail: string
}) {
  return (
    <article className="metric-card">
      <p className="metric-card__label">{label}</p>
      <div className="metric-card__value">{value}</div>
      <p className="metric-card__detail">{detail}</p>
    </article>
  )
}

export function Panel({
  title,
  children,
  footer,
}: {
  title: string
  children: ReactNode
  footer?: ReactNode
}) {
  return (
    <article className="panel">
      <div className="panel__head">
        <h3>{title}</h3>
      </div>
      <div className="panel__body">{children}</div>
      {footer ? <div className="panel__footer">{footer}</div> : null}
    </article>
  )
}

export function Tag({ children }: { children: ReactNode }) {
  return <span className="tag">{children}</span>
}

export function Sparklines({ points }: { points: { label: string; value: number }[] }) {
  const max = Math.max(...points.map((point) => point.value), 1)
  return (
    <div className="sparkline" aria-label="trend chart">
      {points.map((point) => (
        <div className="sparkline__bar" key={point.label}>
          <span style={{ height: `${Math.max(16, (point.value / max) * 100)}%` }} />
          <small>{point.label}</small>
        </div>
      ))}
    </div>
  )
}
